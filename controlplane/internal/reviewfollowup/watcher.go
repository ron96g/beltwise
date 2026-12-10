// Package reviewfollowup is the `review-follow-up` watcher (ADR-0172 §1): after the factory posted its review of a pull
// request, it starts one bounded follow-up round when the author replies in a factory thread or pushes new commits, and
// ends the item when the pull request is merged or closed or the rounds are used up.
package reviewfollowup

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/prfeedback"
	"github.com/ron96g/beltwise/controlplane/internal/source"
	"github.com/ron96g/beltwise/controlplane/internal/watch"
)

// Outcomes the watcher reports; the gate's routes name them.
const (
	OutcomeReplies   = "replies"
	OutcomeMerged    = "merged"
	OutcomeClosed    = "closed"
	OutcomeExhausted = "exhausted"
)

// DefaultMaxRounds bounds the follow-up rounds when the follow-up stage declares no loop.maxAttempts.
const DefaultMaxRounds = 5

// Connectors resolves the source type's pull request capabilities (ISP; *source.Registry satisfies it).
type Connectors interface {
	PullRequestStatusGetter(sourceType string) (source.PullRequestStatusGetter, bool)
	PullRequestContextGetter(sourceType string) (source.PullRequestContextGetter, bool)
}

// Watcher is the `review-follow-up` watcher.
type Watcher struct {
	// Client reads the item's publications, runs, pr-context snapshots and Workflow, and re-pins spec.revision.
	Client     client.Client
	Sources    source.Resolver
	Connectors Connectors
	// Now is the clock of the settle window (nil = time.Now).
	Now func() time.Time
}

var _ watch.Watcher = (*Watcher)(nil)

// Observe reports a new follow-up round, a merge, a close or the end of the rounds.
func (w *Watcher) Observe(ctx context.Context, item *factoryv1.WorkItem, gateSpec *factoryv1.GateSpec) (watch.Observation, error) {
	if pending, err := w.publishing(ctx, item); pending != "" || err != nil {
		return watch.Observation{Message: "waiting for the review to be posted (" + pending + ")"}, err
	}
	if item.Spec.ExternalRef == nil || item.Spec.ExternalRef.ID == "" {
		return watch.Observation{}, fmt.Errorf("the item names no pull request to follow up on")
	}
	number := item.Spec.ExternalRef.ID
	src, err := w.Sources.Resolve(ctx, item.Spec.SourceRef.Name)
	if err != nil {
		return watch.Observation{}, err
	}
	statusGetter, ok := w.Connectors.PullRequestStatusGetter(src.Type)
	if !ok {
		return watch.Observation{}, fmt.Errorf("source type %q cannot report a pull request's state", src.Type)
	}
	getter, ok := w.Connectors.PullRequestContextGetter(src.Type)
	if !ok {
		return watch.Observation{}, fmt.Errorf("source type %q cannot read a pull request's threads", src.Type)
	}
	st, err := statusGetter.PullRequestStatus(ctx, src, number)
	if err != nil {
		return watch.Observation{}, err
	}
	switch st.State {
	case source.PRStateMerged:
		return watch.Observation{Outcome: OutcomeMerged, Message: "pull request #" + number + " was merged"}, nil
	case source.PRStateClosed:
		return watch.Observation{Outcome: OutcomeClosed, Message: "pull request #" + number + " was closed without merging"}, nil
	}
	fu := item.Status.ReviewFollowUp
	if fu == nil {
		fu = &factoryv1.ReviewFollowUpStatus{ReviewedRevision: item.Spec.Revision}
		item.Status.ReviewFollowUp = fu
	}
	if fu.PendingHead != "" {
		// A round was recorded but not entered (a write after it failed): finish entering it.
		head := fu.PendingHead
		if err := w.repin(ctx, item); err != nil {
			return watch.Observation{}, err
		}
		return watch.Observation{Outcome: OutcomeReplies, Message: "pull request #" + number + ": follow-up round at " + short(head) + " (resumed)"}, nil
	}
	stage := ""
	if gateSpec != nil {
		stage = gateSpec.Routes[OutcomeReplies].Next
	}
	// What the last round's snapshot read is handled: raise the mark to it (ADR-0164 §3).
	if err := w.raiseToRead(ctx, item, stage); err != nil {
		return watch.Observation{}, err
	}
	snapshot, err := getter.PullRequestContext(ctx, src, number, "")
	if err != nil {
		return watch.Observation{}, err
	}
	snapshot.Attribute(item.Name)
	snapshot.AwaitReplies(fu.SeenCommentID)
	replies, latest, newest := newReplies(snapshot)
	newCommits := st.Head != "" && st.Head != item.Spec.Revision
	if replies == 0 && !newCommits {
		return watch.Observation{Message: "awaiting replies or new commits on pull request #" + number}, nil
	}
	settle := prfeedback.Settle(gateSpec)
	if quietAt := latest.Add(settle); replies > 0 && !latest.IsZero() && w.now().Before(quietAt) {
		return watch.Observation{
			Message:      fmt.Sprintf("new replies on #%s — waiting %s for the author to finish", number, settle.Round(time.Second)),
			RequeueAfter: quietAt.Sub(w.now()),
		}, nil
	}
	used, err := w.roundsUsed(ctx, item, stage)
	if err != nil {
		return watch.Observation{}, err
	}
	limit, err := w.maxRounds(ctx, item, stage)
	if err != nil {
		return watch.Observation{}, err
	}
	if used >= limit {
		return watch.Observation{Outcome: OutcomeExhausted, Message: exhaustedMessage(number, limit, snapshot)}, nil
	}
	// Start the round. The marks and the reviewed revision are written through the status subresource before the spec
	// re-pin, with the head the round re-pins to as PendingHead: if anything after it fails, the next observation
	// resumes the same round from durable state (level-triggered) instead of losing it or diffing from the wrong base.
	fu.ReviewedRevision = item.Spec.Revision
	fu.RepliesSince, fu.SeenCommentID = fu.SeenCommentID, max(fu.SeenCommentID, newest)
	if newCommits {
		fu.PendingHead = st.Head
		if err := w.Client.Status().Update(ctx, item); err != nil {
			return watch.Observation{}, fmt.Errorf("record the follow-up round: %w", err)
		}
		if err := w.repin(ctx, item); err != nil {
			return watch.Observation{}, err
		}
	}
	what := []string{}
	if replies > 0 {
		what = append(what, fmt.Sprintf("%d new repl(ies)", replies))
	}
	if newCommits {
		what = append(what, "new commits (re-pinned at "+short(st.Head)+")")
	}
	return watch.Observation{Outcome: OutcomeReplies,
		Message: fmt.Sprintf("pull request #%s: %s — follow-up round %d/%d", number, strings.Join(what, ", "), used+1, limit)}, nil
}

// repin moves spec.revision to the recorded PendingHead (a no-op when it is there) and clears PendingHead in memory; the
// engine writes the cleared status together with entering the round, so the round is entered exactly once.
func (w *Watcher) repin(ctx context.Context, item *factoryv1.WorkItem) error {
	fu := item.Status.ReviewFollowUp
	if item.Spec.Revision != fu.PendingHead {
		status := item.Status.DeepCopy()
		base := item.DeepCopy()
		item.Spec.Revision = fu.PendingHead
		if err := w.Client.Patch(ctx, item, client.MergeFromWithOptions(base, client.MergeFromWithOptimisticLock{})); err != nil {
			return fmt.Errorf("re-pin the review at %s: %w", fu.PendingHead, err)
		}
		item.Status = *status
		fu = item.Status.ReviewFollowUp
	}
	fu.PendingHead = ""
	return nil
}

// newReplies counts the human replies awaiting the factory, when the newest of them arrived, and the snapshot's newest
// thread comment id (the mark a round takes).
func newReplies(p source.PRContext) (n int, latest time.Time, newest int64) {
	for _, t := range p.ReviewThreads {
		for _, c := range t.Comments {
			newest = max(newest, c.ID)
		}
		if !t.AwaitingFactory {
			continue
		}
		n++
		if r, ok := t.LatestHumanReply(); ok && r.CreatedAt.After(latest) {
			latest = r.CreatedAt
		}
	}
	return n, latest, newest
}

// exhaustedMessage names the factory threads still open when the rounds are used up.
func exhaustedMessage(number string, limit int, p source.PRContext) string {
	var open []string
	for _, t := range p.ReviewThreads {
		if !t.FactoryThread() || t.Resolved {
			continue
		}
		where := t.Path
		if t.Line > 0 {
			where = fmt.Sprintf("%s:%d", t.Path, t.Line)
		}
		if len(t.Comments) > 0 && t.Comments[0].URL != "" {
			where += " (" + t.Comments[0].URL + ")"
		}
		open = append(open, where)
	}
	msg := fmt.Sprintf("the factory's %d follow-up round(s) on pull request #%s are used up; the rest is a human's", limit, number)
	if len(open) == 0 {
		return msg + " — no factory thread is open"
	}
	return msg + " — open threads: " + strings.Join(open, ", ")
}

// raiseToRead raises the reply mark to the newest thread comment of the follow-up stage's pr-context snapshots, so a
// reply that landed between detection and the round's snapshot (and was answered there) never starts a second round.
func (w *Watcher) raiseToRead(ctx context.Context, item *factoryv1.WorkItem, stage string) error {
	if stage == "" {
		return nil
	}
	var list factoryv1.ArtifactList
	if err := w.Client.List(ctx, &list, client.InNamespace(item.Namespace)); err != nil {
		return err
	}
	fu := item.Status.ReviewFollowUp
	for _, a := range list.Items {
		if a.Spec.WorkItemRef.Name != item.Name || a.Spec.ArtifactTypeRef.Name != source.PRContextType || a.Spec.Stage != stage ||
			factoryv1.IsSuperseded(a.Labels) {
			continue
		}
		var snap source.PRContext
		if err := json.Unmarshal([]byte(a.Spec.Content), &snap); err != nil {
			continue
		}
		_, _, newest := newReplies(snap)
		fu.SeenCommentID = max(fu.SeenCommentID, newest)
	}
	return nil
}

// roundsUsed counts the follow-up rounds the item ran: the distinct rounds of its live runs at the follow-up stage.
func (w *Watcher) roundsUsed(ctx context.Context, item *factoryv1.WorkItem, stage string) (int, error) {
	var runs factoryv1.AgentRunList
	if err := w.Client.List(ctx, &runs, client.InNamespace(item.Namespace)); err != nil {
		return 0, err
	}
	rounds := map[string]bool{}
	for _, r := range runs.Items {
		if r.Spec.WorkItemRef.Name == item.Name && r.Spec.Stage == stage && !factoryv1.IsSuperseded(r.Labels) {
			rounds[r.Labels[factoryv1.RunRoundLabel]] = true
		}
	}
	return len(rounds), nil
}

// maxRounds is the follow-up stage's loop.maxAttempts, else DefaultMaxRounds; an unreadable Workflow is an error.
func (w *Watcher) maxRounds(ctx context.Context, item *factoryv1.WorkItem, stage string) (int, error) {
	if item.Spec.WorkflowRef == nil {
		return DefaultMaxRounds, nil
	}
	var wf factoryv1.Workflow
	if err := w.Client.Get(ctx, types.NamespacedName{Namespace: item.Namespace, Name: item.Spec.WorkflowRef.Name}, &wf); err != nil {
		return 0, fmt.Errorf("read workflow %q for the round limit: %w", item.Spec.WorkflowRef.Name, err)
	}
	for _, ph := range wf.Spec.Phases {
		for _, s := range ph.Stages {
			if s.Name == stage && s.Loop != nil && s.Loop.MaxAttempts > 0 {
				return int(s.Loop.MaxAttempts), nil
			}
		}
	}
	return DefaultMaxRounds, nil
}

// publishing names a publication of the item that is not delivered yet (the review is not on the forge yet), or "".
func (w *Watcher) publishing(ctx context.Context, item *factoryv1.WorkItem) (string, error) {
	var list factoryv1.OutboxMessageList
	if err := w.Client.List(ctx, &list, client.InNamespace(item.Namespace)); err != nil {
		return "", err
	}
	for _, m := range list.Items {
		owned := false
		for _, o := range m.OwnerReferences {
			owned = owned || (o.Kind == "WorkItem" && o.Name == item.Name && (item.UID == "" || o.UID == item.UID))
		}
		if owned && strings.HasPrefix(m.Spec.Action, "publish") && m.Status.Phase != factoryv1.OutboxDelivered && m.Status.Phase != factoryv1.OutboxFailed {
			return m.Name, nil
		}
	}
	return "", nil
}

func (w *Watcher) now() time.Time {
	if w.Now != nil {
		return w.Now()
	}
	return time.Now()
}

func short(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}
