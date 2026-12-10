package source

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/ron96g/beltwise/controlplane/internal/forge"
	"github.com/ron96g/beltwise/controlplane/internal/outbox"
)

// ReviewHandler is the `publish-pr-review` outbox action: it resolves the message's Source and posts one pull request
// review through the source type's registered ReviewPublisher (ADR-0094 §5, ADR-0129 §1). It is the one place a
// `prReview` publish effect is delivered, so the engine only ever enqueues (rule 7). The source's
// `writeBack.pullRequestReviews` permits the events it may post.
type ReviewHandler struct {
	// Sources resolves the Source definition the message targets.
	Sources Resolver
	// Connectors resolves the source type's ReviewPublisher.
	Connectors *Registry
}

// Action is the registry key; it equals OutboxMessage.spec.action for a `prReview` publish effect.
func (h *ReviewHandler) Action() string { return "publish-pr-review" }

// reviewFindingPayload is one finding of the review body the effect built.
type reviewFindingPayload struct {
	Path       string `json:"path"`
	Line       int    `json:"line,omitempty"`
	StartLine  int    `json:"startLine,omitempty"`
	Side       string `json:"side,omitempty"`
	Message    string `json:"message"`
	Suggestion string `json:"suggestion,omitempty"`
}

// reviewPayload is the handler-specific request body the effect enqueues.
type reviewPayload struct {
	// Verdict is the report's verdict (accepted | partially-accepted | rejected), carried for the record.
	Verdict string `json:"verdict,omitempty"`
	// Event is the neutral review event (approve | request-changes | comment); a message enqueued before F1 may carry
	// the GitHub spelling, which forge.NormalizeReviewEvent accepts.
	Event string `json:"event"`
	// CommitID is the revision the review is pinned to; empty uses the pull request's latest.
	CommitID string `json:"commitId,omitempty"`
	// Body is the review's Markdown body.
	Body string `json:"body,omitempty"`
	// Findings are the review's inline findings.
	Findings []reviewFindingPayload `json:"findings,omitempty"`
}

// Deliver posts the review through the connector and returns its result.
func (h *ReviewHandler) Deliver(ctx context.Context, d outbox.Delivery) (json.RawMessage, error) {
	if d.SourceRef == "" || d.ExternalID == "" {
		return nil, fmt.Errorf("publish-pr-review needs a source and an external id (the pull request)")
	}
	src, err := h.Sources.Resolve(ctx, d.SourceRef)
	if err != nil {
		return nil, err
	}
	publisher, ok := h.Connectors.ReviewPublisher(src.Type)
	if !ok {
		return nil, outbox.Permanent(fmt.Errorf("source type %q cannot post pull request reviews", src.Type))
	}
	var payload reviewPayload
	if err := json.Unmarshal(d.Payload, &payload); err != nil {
		return nil, fmt.Errorf("publish-pr-review payload: %w", err)
	}
	event, ok := forge.NormalizeReviewEvent(payload.Event)
	if !ok {
		return nil, outbox.Permanent(fmt.Errorf("publish-pr-review: unknown review event %q (want approve, request-changes or comment)", payload.Event))
	}
	findings := make([]ReviewFinding, 0, len(payload.Findings))
	for _, f := range payload.Findings {
		side, ok := forge.NormalizeSide(f.Side)
		if !ok {
			return nil, outbox.Permanent(fmt.Errorf("publish-pr-review: finding on %q has unknown side %q (want new or old)", f.Path, f.Side))
		}
		findings = append(findings, ReviewFinding{
			Path:       f.Path,
			Line:       f.Line,
			StartLine:  f.StartLine,
			Side:       side,
			Message:    f.Message,
			Suggestion: f.Suggestion,
		})
	}
	return publisher.PostReview(ctx, src, d.ExternalID, ReviewRequest{
		CommitID: payload.CommitID,
		Event:    event,
		Body:     payload.Body,
		Findings: findings,
	})
}
