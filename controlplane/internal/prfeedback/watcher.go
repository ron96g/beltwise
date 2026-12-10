// Package prfeedback watches the pull request a work item opened for review feedback (ADR-0161). It is the watcher of
// the `pull-request-feedback` gate: it records the item's pull request from the delivered publish, then reports a new
// round of human feedback, a merge or a close.
package prfeedback

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/forge"
	"github.com/ron96g/beltwise/controlplane/internal/repository"
	"github.com/ron96g/beltwise/controlplane/internal/source"
	"github.com/ron96g/beltwise/controlplane/internal/watch"
)

// Outcomes the watcher reports; the gate's routes name them.
const (
	OutcomeFeedback = "feedback"
	OutcomeMerged   = "merged"
	OutcomeClosed   = "closed"
)

// Connectors resolves the source type's pull request capabilities (ISP; *source.Registry satisfies it).
type Connectors interface {
	PullRequestStatusGetter(sourceType string) (source.PullRequestStatusGetter, bool)
	PullRequestContextGetter(sourceType string) (source.PullRequestContextGetter, bool)
	source.PRPublishers
}

// Watcher is the `pull-request-feedback` watcher.
type Watcher struct {
	// Client reads the item's publish-pr OutboxMessages.
	Client     client.Reader
	Sources    source.Resolver
	Connectors Connectors
	// Hosts resolves the pull request's host when the item's source cannot hold it (a manual item, ADR-0161 §8).
	Hosts *source.RepositoryHosts
	// Repositories resolves the item's repository for its allowed feedback bots (ADR-0173); nil = humans only.
	Repositories repository.Resolver
	// Now is the clock of the settle window (nil = time.Now).
	Now func() time.Time
}

var _ watch.Watcher = (*Watcher)(nil)

// Observe records the item's pull request and reports what happened to it since the last round.
func (w *Watcher) Observe(ctx context.Context, item *factoryv1.WorkItem, gateSpec *factoryv1.GateSpec) (watch.Observation, error) {
	if waiting, err := w.recordPublished(ctx, item); waiting != "" || err != nil {
		return watch.Observation{Message: waiting}, err
	}
	pr := item.Status.PullRequest
	src, err := source.PullRequestTarget(ctx, w.Sources, w.Connectors, w.Hosts, item.Spec.SourceRef.Name, firstRepository(item))
	if err != nil {
		return watch.Observation{}, err
	}
	status, ok := w.Connectors.PullRequestStatusGetter(src.Type)
	if !ok {
		return watch.Observation{}, fmt.Errorf("source type %q cannot report a pull request's state", src.Type)
	}
	number := strconv.FormatInt(pr.Number, 10)
	st, err := status.PullRequestStatus(ctx, src, number)
	if err != nil {
		return watch.Observation{}, err
	}
	pr.State = st.State
	switch st.State {
	case source.PRStateMerged:
		return watch.Observation{Outcome: OutcomeMerged, Message: fmt.Sprintf("pull request #%d was merged", pr.Number)}, nil
	case source.PRStateClosed:
		return watch.Observation{Outcome: OutcomeClosed, Message: fmt.Sprintf("pull request #%d was closed without merging", pr.Number)}, nil
	}
	getter, ok := w.Connectors.PullRequestContextGetter(src.Type)
	if !ok {
		return watch.Observation{}, fmt.Errorf("source type %q cannot read a pull request's reviews", src.Type)
	}
	// What the last round's triage read is handled: raise the marks to it before looking for new feedback (ADR-0164 §3).
	if err := w.raiseToTriaged(ctx, item, gateSpec); err != nil {
		return watch.Observation{}, err
	}
	snapshot, err := getter.PullRequestContext(ctx, src, number, "")
	if err != nil {
		return watch.Observation{}, err
	}
	snapshot.Attribute(item.Name)
	bots, err := w.allowedBots(ctx, item)
	if err != nil {
		return watch.Observation{}, err
	}
	fb := NewFeedback(snapshot, pr.SeenReviewID, pr.SeenCommentID, bots)
	if fb.Reviews+fb.Threads == 0 {
		return watch.Observation{Message: fmt.Sprintf("awaiting review feedback on pull request #%d", pr.Number)}, nil
	}
	settle := Settle(gateSpec)
	if quietAt := fb.Latest.Add(settle); !fb.Latest.IsZero() && w.now().Before(quietAt) {
		return watch.Observation{
			Message:      fmt.Sprintf("new feedback on #%d — waiting %s for the reviewer to finish", pr.Number, humanDuration(settle)),
			RequeueAfter: quietAt.Sub(w.now()),
		}, nil
	}
	pr.SeenReviewID, pr.SeenCommentID = max(pr.SeenReviewID, fb.NewestReview), max(pr.SeenCommentID, fb.NewestComment)
	pr.FeedbackRound = 0
	if route, ok := gateSpec.Routes[OutcomeFeedback]; ok && route.Next != "" {
		// The feedback route enters its stage with the next round (enterStage increments it).
		pr.FeedbackRound = item.Status.Round + 1
	}
	return watch.Observation{Outcome: OutcomeFeedback,
		Message: fmt.Sprintf("pull request #%d has new feedback: %d review(s), %d open thread(s)", pr.Number, fb.Reviews, fb.Threads)}, nil
}

// DefaultSettle is a watch gate's quiet period when it declares none (ADR-0164 §2).
const DefaultSettle = 2 * time.Minute

// Settle is the gate's quiet period.
func Settle(g *factoryv1.GateSpec) time.Duration {
	if g == nil || g.SettleSeconds == nil {
		return DefaultSettle
	}
	return time.Duration(*g.SettleSeconds) * time.Second
}

// Feedback is the new human feedback of a snapshot.
type Feedback struct {
	// Reviews and Threads count what starts a round.
	Reviews, Threads int
	// Latest is when the newest of it arrived (zero when the forge did not say); the settle window runs from it.
	Latest time.Time
	// NewestReview and NewestComment are the snapshot's newest review and thread ids, the marks a round takes.
	NewestReview, NewestComment int64
}

// allowedBots is the item's repository's feedback-bot allowlist (ADR-0173); none without a resolver or repository.
func (w *Watcher) allowedBots(ctx context.Context, item *factoryv1.WorkItem) ([]string, error) {
	name := firstRepository(item)
	if w.Repositories == nil || name == "" {
		return nil, nil
	}
	repo, err := w.Repositories.Resolve(ctx, name)
	if err != nil {
		return nil, fmt.Errorf("resolve repository %q for its feedback bots: %w", name, err)
	}
	return repo.FeedbackBots, nil
}

// Counts reports whether an author's feedback may start a round: a human's always, a bot's only when its login is on
// the allowlist (exact, ignoring case — forge logins are case-insensitive), the factory's own never (ADR-0173).
func Counts(login, kind string, allowedBots []string) bool {
	switch kind {
	case source.AuthorHuman:
		return true
	case source.AuthorBot:
		return slices.ContainsFunc(allowedBots, func(b string) bool { return b != "" && strings.EqualFold(b, login) })
	}
	return false
}

// NewFeedback finds the feedback newer than the high-water marks that starts a round (ADR-0161, ADR-0164 §1): a
// counted author's review requesting changes, commenting review with a body, or unresolved review thread. A counted
// author is a human or an allowed bot (Counts, ADR-0173). The factory's own (marked) reviews, other bots, approvals and
// empty commenting reviews (their threads count instead) never do.
func NewFeedback(p source.PRContext, seenReview, seenComment int64, allowedBots []string) Feedback {
	var fb Feedback
	fb.NewestReview, fb.NewestComment = Newest(p)
	for _, r := range p.Reviews {
		if r.ID <= seenReview || !Counts(r.Author, r.AuthorKind, allowedBots) {
			continue
		}
		if r.Verdict == forge.ReviewEventRequestChanges || (r.Verdict == forge.ReviewEventComment && strings.TrimSpace(r.Body) != "") {
			fb.Reviews++
			fb.Latest = later(fb.Latest, r.SubmittedAt)
		}
	}
	for _, t := range p.ReviewThreads {
		if t.ID <= seenComment || t.Resolved || len(t.Comments) == 0 || !Counts(t.Comments[0].Author, t.Comments[0].AuthorKind, allowedBots) {
			continue
		}
		fb.Threads++
		for _, c := range t.Comments {
			if Counts(c.Author, c.AuthorKind, allowedBots) {
				fb.Latest = later(fb.Latest, c.CreatedAt)
			}
		}
	}
	return fb
}

func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// Newest is the newest review id and thread id of a snapshot, the high-water marks a round takes.
func Newest(p source.PRContext) (review, comment int64) {
	for _, r := range p.Reviews {
		review = max(review, r.ID)
	}
	for _, t := range p.ReviewThreads {
		comment = max(comment, t.ID)
	}
	return review, comment
}

// raiseToTriaged raises the seen marks to the newest ids of the pr-context snapshots the feedback route's stage read
// since the round was detected (status.pullRequest.feedbackRound), so feedback that landed between detection and the
// triage snapshot never starts a second round (ADR-0164 §3). A restart-superseded snapshot was not acted on and is
// skipped. The marker is cleared once applied.
func (w *Watcher) raiseToTriaged(ctx context.Context, item *factoryv1.WorkItem, gateSpec *factoryv1.GateSpec) error {
	pr := item.Status.PullRequest
	if pr.FeedbackRound == 0 {
		return nil
	}
	stage := ""
	if gateSpec != nil {
		stage = gateSpec.Routes[OutcomeFeedback].Next
	}
	var list factoryv1.ArtifactList
	if err := w.Client.List(ctx, &list, client.InNamespace(item.Namespace)); err != nil {
		return err
	}
	for _, a := range list.Items {
		if a.Spec.WorkItemRef.Name != item.Name || a.Spec.ArtifactTypeRef.Name != source.PRContextType || a.Spec.Stage != stage ||
			a.Labels[factoryv1.RestartSupersededLabel] != "" {
			continue
		}
		if round, err := strconv.Atoi(a.Labels[factoryv1.RunRoundLabel]); err != nil || int32(round) < pr.FeedbackRound {
			continue
		}
		var snap source.PRContext
		if err := json.Unmarshal([]byte(a.Spec.Content), &snap); err != nil {
			continue
		}
		review, comment := Newest(snap)
		pr.SeenReviewID, pr.SeenCommentID = max(pr.SeenReviewID, review), max(pr.SeenCommentID, comment)
	}
	pr.FeedbackRound = 0
	return nil
}

func (w *Watcher) now() time.Time {
	if w.Now != nil {
		return w.Now()
	}
	return time.Now()
}

// humanDuration renders a settle window as 2m, 90s or 1m30s.
func humanDuration(d time.Duration) string {
	if d%time.Minute == 0 && d >= time.Minute {
		return fmt.Sprintf("%dm", int(d/time.Minute))
	}
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d/time.Second))
	}
	return d.Round(time.Second).String()
}

// recordPublished folds the item's newest delivered `publish-pr` result onto status.pullRequest (number, url, branch
// and the head just pushed). It returns a waiting message while a publish is still being delivered or none exists.
func (w *Watcher) recordPublished(ctx context.Context, item *factoryv1.WorkItem) (string, error) {
	var list factoryv1.OutboxMessageList
	if err := w.Client.List(ctx, &list, client.InNamespace(item.Namespace)); err != nil {
		return "", err
	}
	var mine []factoryv1.OutboxMessage
	for _, m := range list.Items {
		if m.Spec.Action == "publish-pr" && ownedBy(&m, item) {
			mine = append(mine, m)
		}
	}
	if len(mine) == 0 {
		if item.Status.PullRequest == nil {
			return "waiting for a pull request to be published", nil
		}
		return "", nil
	}
	slices.SortFunc(mine, func(a, b factoryv1.OutboxMessage) int {
		if c := a.CreationTimestamp.Compare(b.CreationTimestamp.Time); c != 0 {
			return c
		}
		return cmp.Compare(a.Name, b.Name)
	})
	newest := mine[len(mine)-1]
	if newest.Status.Phase != factoryv1.OutboxDelivered || newest.Status.Result == nil {
		msg := "waiting for the pull request publish to be delivered"
		if newest.Status.LastError != "" {
			msg += ": " + newest.Status.LastError
		}
		return msg, nil
	}
	var res source.PullRequestResult
	if err := json.Unmarshal(newest.Status.Result.Raw, &res); err != nil || res.Number == 0 {
		return "", fmt.Errorf("the publish %s did not record a pull request", newest.Name)
	}
	pr := item.Status.PullRequest
	if pr == nil {
		pr = &factoryv1.PullRequestStatus{}
		item.Status.PullRequest = pr
	}
	pr.Number, pr.Head = res.Number, res.Head
	if res.URL != "" {
		pr.URL = res.URL
	}
	if res.Branch != "" {
		pr.Branch = res.Branch
	}
	return "", nil
}

func ownedBy(m *factoryv1.OutboxMessage, item *factoryv1.WorkItem) bool {
	for _, o := range m.OwnerReferences {
		if o.Kind == "WorkItem" && o.Name == item.Name {
			return true
		}
	}
	return false
}

func firstRepository(item *factoryv1.WorkItem) string {
	if len(item.Spec.RepositoryRefs) == 0 {
		return ""
	}
	return item.Spec.RepositoryRefs[0].Name
}
