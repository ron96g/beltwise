package source

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/ron96g/beltwise/controlplane/internal/outbox"
)

// CommentHandler is the `comment` outbox action: it resolves the message's Source and posts the payload's body through
// the source type's registered CommentPublisher (ADR-0104 §5). It is the one place a comment effect is delivered, so
// the engine only ever enqueues (AGENTS.md rule 7).
type CommentHandler struct {
	// Sources resolves the Source definition the message targets.
	Sources Resolver
	// Connectors resolves the source type's CommentPublisher.
	Connectors *Registry
}

// Action is the registry key; it equals OutboxMessage.spec.action for a comment.
func (h *CommentHandler) Action() string { return "comment" }

// Deliver posts the payload's body as a comment on the source item and returns the connector's result.
func (h *CommentHandler) Deliver(ctx context.Context, d outbox.Delivery) (json.RawMessage, error) {
	if d.SourceRef == "" || d.ExternalID == "" {
		return nil, fmt.Errorf("comment needs a source and an external id")
	}
	src, err := h.Sources.Resolve(ctx, d.SourceRef)
	if err != nil {
		return nil, err
	}
	publisher, ok := h.Connectors.CommentPublisher(src.Type)
	if !ok {
		return nil, outbox.Permanent(fmt.Errorf("source type %q cannot publish comments", src.Type))
	}
	var payload struct {
		Body string `json:"body"`
	}
	if err := json.Unmarshal(d.Payload, &payload); err != nil {
		return nil, fmt.Errorf("comment payload: %w", err)
	}
	return publisher.PostComment(ctx, src, d.ExternalID, payload.Body)
}
