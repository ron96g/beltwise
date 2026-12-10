package source

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/ron96g/beltwise/controlplane/internal/forge"
	"github.com/ron96g/beltwise/controlplane/internal/outbox"
	"github.com/ron96g/beltwise/controlplane/internal/reviewmarker"
)

// ReviewThreadHandler is the `publish-review-thread` outbox action (ADR-0172 §6): it carries out one approved thread
// verdict of a review's follow-up round on the pull request — a reaction through the source type's ThreadAcknowledger,
// a follow-up comment through its ReviewReplyPublisher. It reads the thread's current state first, so the reaction lands
// on the author's latest reply and a redelivery never posts a second comment. The factory never resolves a thread.
type ReviewThreadHandler struct {
	Sources    Resolver
	Connectors ReviewThreadConnectors
}

// ReviewThreadConnectors is what the handler needs of a source type (ISP; *Registry satisfies it).
type ReviewThreadConnectors interface {
	PullRequestContextGetter(sourceType string) (PullRequestContextGetter, bool)
	ReviewReplyPublisher(sourceType string) (ReviewReplyPublisher, bool)
	ThreadAcknowledger(sourceType string) (ThreadAcknowledger, bool)
}

// Action is the registry key.
func (h *ReviewThreadHandler) Action() string { return "publish-review-thread" }

// reviewThreadPayload mirrors publish.ThreadPayload.
type reviewThreadPayload struct {
	Item     string `json:"item"`
	Revision string `json:"revision"`
	ThreadID string `json:"threadId"`
	Verdict  string `json:"verdict"`
	Body     string `json:"body"`
}

// threadResult is the delivery result.
type threadResult struct {
	ThreadID     string `json:"threadId"`
	Verdict      string `json:"verdict"`
	ReactedOn    string `json:"reactedOn,omitempty"`
	Reaction     string `json:"reaction,omitempty"`
	Replied      bool   `json:"replied,omitempty"`
	AlreadyThere bool   `json:"alreadyThere,omitempty"`
}

// Deliver carries out the verdict.
func (h *ReviewThreadHandler) Deliver(ctx context.Context, d outbox.Delivery) (json.RawMessage, error) {
	var p reviewThreadPayload
	if err := json.Unmarshal(d.Payload, &p); err != nil {
		return nil, outbox.Permanent(fmt.Errorf("publish-review-thread payload: %w", err))
	}
	if d.SourceRef == "" || d.ExternalID == "" || p.ThreadID == "" || p.Item == "" {
		return nil, outbox.Permanent(fmt.Errorf("publish-review-thread needs a source, a pull request, an item and a thread"))
	}
	src, err := h.Sources.Resolve(ctx, d.SourceRef)
	if err != nil {
		return nil, err
	}
	getter, ok := h.Connectors.PullRequestContextGetter(src.Type)
	if !ok {
		return nil, outbox.Permanent(fmt.Errorf("source type %q cannot read a pull request's threads", src.Type))
	}
	snap, err := getter.PullRequestContext(ctx, src, d.ExternalID, "")
	if err != nil {
		return nil, err
	}
	snap.Attribute(p.Item)
	var thread *PRThread
	for i := range snap.ReviewThreads {
		if snap.ReviewThreads[i].ThreadID == p.ThreadID {
			thread = &snap.ReviewThreads[i]
		}
	}
	if thread == nil || !thread.FactoryThread() {
		return nil, outbox.Permanent(fmt.Errorf("pull request #%s has no factory thread %s", d.ExternalID, p.ThreadID))
	}
	res := threadResult{ThreadID: p.ThreadID, Verdict: p.Verdict}
	switch p.Verdict {
	case forge.ThreadFollowUp:
		if thread.FactoryComments >= forge.FollowUpBudget {
			// A redelivery: the follow-up is already there (the budget is the factory's own count).
			res.AlreadyThere = true
			return json.Marshal(res)
		}
		if p.Body == "" {
			return nil, outbox.Permanent(fmt.Errorf("a follow-up on thread %s needs a body", p.ThreadID))
		}
		replies, ok := h.Connectors.ReviewReplyPublisher(src.Type)
		if !ok {
			return nil, outbox.Permanent(fmt.Errorf("source type %q cannot reply in review threads", src.Type))
		}
		if _, err := replies.ReplyToReviewThread(ctx, src, d.ExternalID, p.ThreadID, p.Body); err != nil {
			return nil, err
		}
		res.Replied = true
		return json.Marshal(res)
	case forge.ThreadAddressed, forge.ThreadHandOver:
	default:
		return nil, outbox.Permanent(fmt.Errorf("unknown thread verdict %q (want addressed, follow-up or hand-over)", p.Verdict))
	}
	acks, ok := h.Connectors.ThreadAcknowledger(src.Type)
	if !ok {
		return nil, outbox.Permanent(fmt.Errorf("source type %q cannot acknowledge review threads", src.Type))
	}
	kind := forge.AckAddressed
	if p.Verdict == forge.ThreadHandOver {
		kind = forge.AckHandedOver
	}
	// The reaction goes on the author's latest reply; a thread addressed by commits without one is acknowledged on the
	// factory's own comment with a short factory-generated reply (it does not use the budget).
	target, replied := thread.LatestHumanReply()
	if !replied {
		target, _ = thread.LatestFactoryComment()
	}
	res.ReactedOn, res.Reaction = strconv.FormatInt(target.ID, 10), kind
	if _, err := acks.Acknowledge(ctx, src, d.ExternalID, ThreadComment{ThreadID: p.ThreadID, CommentID: res.ReactedOn}, kind); err != nil {
		return nil, err
	}
	if kind == forge.AckAddressed && !replied && !thread.Acknowledged {
		replies, ok := h.Connectors.ReviewReplyPublisher(src.Type)
		if !ok {
			return nil, outbox.Permanent(fmt.Errorf("source type %q cannot reply in review threads", src.Type))
		}
		body := fmt.Sprintf("Addressed in %s.\n\n%s", shortSHA(p.Revision), reviewmarker.FormatReply(p.Item, p.Revision, reviewmarker.KindAddressed))
		if _, err := replies.ReplyToReviewThread(ctx, src, d.ExternalID, p.ThreadID, body); err != nil {
			return nil, err
		}
		res.Replied = true
	}
	return json.Marshal(res)
}

func shortSHA(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}
