package source

import (
	"context"
	"time"
	"unicode/utf8"

	"github.com/ron96g/beltwise/controlplane/internal/redact"
	"github.com/ron96g/beltwise/controlplane/internal/reviewmarker"
)

// PRContextType is the ArtifactType a pull request context snapshot is recorded as (ADR-0158).
const PRContextType = "pr-context"

// Author kinds of a pull request comment or review.
const (
	AuthorHuman   = "human"
	AuthorBot     = "bot"
	AuthorFactory = "factory"
)

// PullRequestContextGetter reads a pull request's discussion and CI state at a revision (ADR-0158). It is registered per
// source type (ISP: only a pull request source supports it).
type PullRequestContextGetter interface {
	PullRequestContext(ctx context.Context, src Source, externalID, revision string) (PRContext, error)
}

// PRContext is a vendor-neutral snapshot of a pull request at a pinned revision (the anti-corruption layer).
type PRContext struct {
	Revision  string    `json:"revision"`
	FetchedAt time.Time `json:"fetchedAt"`
	Truncated bool      `json:"truncated"`
	// ResolutionKnown is false when the threads\' resolved/outdated state could not be read (resolved is then unknown).
	ResolutionKnown bool        `json:"resolutionKnown"`
	Reviews         []PRReview  `json:"reviews"`
	ReviewThreads   []PRThread  `json:"reviewThreads"`
	Conversation    []PRComment `json:"conversation"`
	CI              PRCI        `json:"ci"`
}

// PRReview is one submitted review.
type PRReview struct {
	// ID is the review's id in the source; a feedback-plan entry of kind review names it (ADR-0161).
	ID          int64     `json:"id,omitempty"`
	Author      string    `json:"author"`
	AuthorKind  string    `json:"authorKind"`
	State       string    `json:"state"`
	CommitID    string    `json:"commitId,omitempty"`
	Body        string    `json:"body,omitempty"`
	URL         string    `json:"url,omitempty"`
	SubmittedAt time.Time `json:"submittedAt,omitzero"`
	// MarkedFor is the item a trailing factory marker names (ADR-0158 §4); Attribute resolves it. Never serialized.
	MarkedFor string `json:"-"`
	// Verdict is the review's neutral verdict (forge.ReviewEvent*), translated by the connector from its forge's state
	// (rule 24). Never serialized: the artifact keeps the forge's State.
	Verdict string `json:"-"`
}

// PRThread is one inline review thread.
type PRThread struct {
	// ID is the thread's root comment id; a reply to the thread targets it (ADR-0161).
	ID int64 `json:"id,omitempty"`
	// ThreadID is the thread's stable, forge-neutral id (ADR-0163): the same thread has the same id in every snapshot.
	// The connector sets it from its forge's thread identity (GitHub: the root comment's id; GitLab: the discussion id).
	// A follow-up round keys its thread verdicts by it (ADR-0172, P2).
	ThreadID string      `json:"threadId,omitempty"`
	Path     string      `json:"path"`
	Line     int         `json:"line,omitempty"`
	Resolved bool        `json:"resolved"`
	Outdated bool        `json:"outdated"`
	Comments []PRComment `json:"comments"`
	// FactoryComments counts the item's own comments in the thread that use its follow-up budget (the original finding
	// and follow-ups; an `addressed` acknowledgement does not), computed by the factory (ADR-0172 §3).
	FactoryComments int `json:"factoryComments"`
	// AwaitingFactory: an open (unresolved, not outdated) thread of the item's with a human reply after the factory's
	// last post that is newer than the last round's mark (ADR-0172 §3).
	AwaitingFactory bool `json:"awaitingFactory"`
	// Acknowledged: the factory already posted an `addressed` acknowledgement in the thread.
	Acknowledged bool `json:"acknowledged,omitempty"`
}

// FactoryThread reports whether the thread was opened by the item's review (its root comment is the factory's).
func (t PRThread) FactoryThread() bool {
	return len(t.Comments) > 0 && t.Comments[0].AuthorKind == AuthorFactory
}

// LatestHumanReply is the last human comment after the factory's last post in the thread, if any.
func (t PRThread) LatestHumanReply() (PRComment, bool) {
	for i := len(t.Comments) - 1; i >= 0; i-- {
		switch t.Comments[i].AuthorKind {
		case AuthorHuman:
			return t.Comments[i], true
		case AuthorFactory:
			return PRComment{}, false
		}
	}
	return PRComment{}, false
}

// LatestFactoryComment is the factory's last comment in the thread, if any.
func (t PRThread) LatestFactoryComment() (PRComment, bool) {
	for i := len(t.Comments) - 1; i >= 0; i-- {
		if t.Comments[i].AuthorKind == AuthorFactory {
			return t.Comments[i], true
		}
	}
	return PRComment{}, false
}

// PRComment is one comment of a thread or of the conversation.
type PRComment struct {
	// ID is the comment's id in the source (a reaction targets it, ADR-0172).
	ID         int64     `json:"id,omitempty"`
	Author     string    `json:"author"`
	AuthorKind string    `json:"authorKind"`
	CreatedAt  time.Time `json:"createdAt,omitzero"`
	Body       string    `json:"body"`
	URL        string    `json:"url,omitempty"`
	// ReviewID is the submitted review an inline comment belongs to (0 for a reply posted on its own). Never serialized.
	ReviewID int64 `json:"-"`
	// MarkedFor and MarkKind are what a trailing factory marker names (reviewmarker.Parse). Never serialized.
	MarkedFor string `json:"-"`
	MarkKind  string `json:"-"`
}

// PRCI is the CI state at the pinned revision; State aggregates the checks.
type PRCI struct {
	State  string    `json:"state"`
	Checks []PRCheck `json:"checks"`
}

// PRCheck is one check run or commit status.
type PRCheck struct {
	Name       string `json:"name"`
	Source     string `json:"source"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion,omitempty"`
	Summary    string `json:"summary,omitempty"`
	URL        string `json:"url,omitempty"`
}

// Bounds of a snapshot (ADR-0158 §2): the context is untrusted input delivered to a model.
const (
	maxPRBody           = 4000
	maxPRTotal          = 200_000
	maxPRReviews        = 50
	maxPRThreads        = 100
	maxPRThreadComments = 20
	maxPRConversation   = 100
	maxPRChecks         = 100
)

// AuthorKind classifies an author by account type: a bot account, else a human. The factory kind is set only by
// Attribute, from a submitted review's marker.
func AuthorKind(bot bool) string {
	if bot {
		return AuthorBot
	}
	return AuthorHuman
}

// Attribute marks as the factory's the submitted reviews whose trailing marker names item, the inline comments of those
// reviews, and the replies in those reviews' threads whose trailing marker names item (ADR-0172 §3); then it counts
// each thread's factory comments. The marker is an attribution hint, not authentication (ADR-0158 §4): a conversation
// comment, a reply outside the item's threads and other items' markers are never honoured — a forged marker can only
// make the factory quieter (its budget looks used), never louder.
func (p *PRContext) Attribute(item string) {
	if item == "" {
		return
	}
	mine := map[int64]bool{}
	for i := range p.Reviews {
		if p.Reviews[i].MarkedFor == item {
			p.Reviews[i].AuthorKind = AuthorFactory
			mine[p.Reviews[i].ID] = true
		}
	}
	for i := range p.ReviewThreads {
		t := &p.ReviewThreads[i]
		t.FactoryComments, t.Acknowledged = 0, false
		if len(t.Comments) == 0 || t.Comments[0].ReviewID == 0 || !mine[t.Comments[0].ReviewID] {
			continue
		}
		for j := range t.Comments {
			c := &t.Comments[j]
			if j > 0 && c.MarkedFor != item && !mine[c.ReviewID] {
				continue
			}
			c.AuthorKind = AuthorFactory
			if j > 0 && c.MarkKind == reviewmarker.KindAddressed {
				t.Acknowledged = true
				continue
			}
			t.FactoryComments++
		}
	}
}

// AwaitReplies marks the item's open threads with a human reply after the factory's last post whose id is above since
// (the last round's mark) as awaiting the factory (ADR-0172 §3). Call it after Attribute.
func (p *PRContext) AwaitReplies(since int64) {
	for i := range p.ReviewThreads {
		t := &p.ReviewThreads[i]
		reply, ok := t.LatestHumanReply()
		t.AwaitingFactory = t.FactoryThread() && !t.Resolved && !t.Outdated && ok && reply.ID > since
	}
}

// AggregateCI is the CI state of a revision's checks: any failure fails, else anything unfinished is pending.
func AggregateCI(checks []PRCheck) string {
	if len(checks) == 0 {
		return "none"
	}
	state := "success"
	for _, c := range checks {
		switch {
		case c.Status != "completed":
			state = "pending"
		case c.Conclusion == "failure" || c.Conclusion == "error" || c.Conclusion == "timed_out" ||
			c.Conclusion == "cancelled" || c.Conclusion == "action_required" || c.Conclusion == "startup_failure":
			return "failure"
		}
	}
	return state
}

// Bound cuts the snapshot to size and redacts it: every text is redacted and clipped, lists are capped (a thread keeps
// its root and newest comments), and a total budget drops the oldest conversation, then threads. Truncated records any cut.
func (p *PRContext) Bound() {
	text := func(s string) string {
		s = redact.String(s)
		if len(s) > maxPRBody {
			p.Truncated = true
			cut := maxPRBody
			for cut > 0 && !utf8.RuneStart(s[cut]) {
				cut--
			}
			s = s[:cut] + "…"
		}
		return s
	}
	comments := func(cs []PRComment) {
		for i := range cs {
			cs[i].Body = text(cs[i].Body)
		}
	}
	if len(p.Reviews) > maxPRReviews {
		p.Reviews, p.Truncated = p.Reviews[len(p.Reviews)-maxPRReviews:], true
	}
	for i := range p.Reviews {
		p.Reviews[i].Body = text(p.Reviews[i].Body)
	}
	if len(p.ReviewThreads) > maxPRThreads {
		p.ReviewThreads, p.Truncated = p.ReviewThreads[len(p.ReviewThreads)-maxPRThreads:], true
	}
	for i := range p.ReviewThreads {
		t := &p.ReviewThreads[i]
		if len(t.Comments) > maxPRThreadComments {
			// The root comment stays: it says whose thread it is (ADR-0172).
			kept := append([]PRComment{t.Comments[0]}, t.Comments[len(t.Comments)-maxPRThreadComments+1:]...)
			t.Comments, p.Truncated = kept, true
		}
		comments(t.Comments)
	}
	if len(p.Conversation) > maxPRConversation {
		p.Conversation, p.Truncated = p.Conversation[len(p.Conversation)-maxPRConversation:], true
	}
	comments(p.Conversation)
	if len(p.CI.Checks) > maxPRChecks {
		p.CI.Checks, p.Truncated = p.CI.Checks[:maxPRChecks], true
	}
	for i := range p.CI.Checks {
		p.CI.Checks[i].Summary = text(p.CI.Checks[i].Summary)
	}
	for p.size() > maxPRTotal {
		p.Truncated = true
		switch {
		case len(p.Conversation) > 0:
			p.Conversation = p.Conversation[1:]
		case len(p.ReviewThreads) > 0:
			p.ReviewThreads = p.ReviewThreads[1:]
		case len(p.Reviews) > 0:
			p.Reviews = p.Reviews[1:]
		default:
			return
		}
	}
}

func (p *PRContext) size() int {
	n := 0
	for _, r := range p.Reviews {
		n += len(r.Body) + 200
	}
	for _, t := range p.ReviewThreads {
		for _, c := range t.Comments {
			n += len(c.Body) + 200
		}
	}
	for _, c := range p.Conversation {
		n += len(c.Body) + 200
	}
	return n + len(p.CI.Checks)*300
}
