package source

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/ron96g/beltwise/controlplane/internal/outbox"
)

// ReplyHandler is the `publish-reply` outbox action: it resolves the message's Source and posts one service-desk reply
// through the source type's registered ReplyPublisher (ADR-0070, ADR-0129 §1). It is the one place a `reply` publish
// effect is delivered, so the engine only ever enqueues (rule 7). It checks the reply's visibility against the source's
// `writeBack.replyVisibilities` before delivering, so a source that permits only `public` never receives an internal
// note.
type ReplyHandler struct {
	// Sources resolves the Source definition the message targets.
	Sources Resolver
	// Connectors resolves the source type's ReplyPublisher.
	Connectors *Registry
}

// Action is the registry key; it equals OutboxMessage.spec.action for a `reply` publish effect.
func (h *ReplyHandler) Action() string { return "publish-reply" }

// replyPayload is the handler-specific request body the effect enqueues.
type replyPayload struct {
	// Body is the reply's Markdown body.
	Body string `json:"body"`
	// Visibility is how the reply is posted: `public` or `internal`.
	Visibility string `json:"visibility"`
}

// Deliver posts the reply through the connector and returns its result.
func (h *ReplyHandler) Deliver(ctx context.Context, d outbox.Delivery) (json.RawMessage, error) {
	if d.SourceRef == "" || d.ExternalID == "" {
		return nil, fmt.Errorf("publish-reply needs a source and an external id (the ticket)")
	}
	src, err := h.Sources.Resolve(ctx, d.SourceRef)
	if err != nil {
		return nil, err
	}
	publisher, ok := h.Connectors.ReplyPublisher(src.Type)
	if !ok {
		// No connector can ever deliver it: fail at once so the item is Blocked with the reason (ADR-0162).
		return nil, outbox.Permanent(fmt.Errorf("no reply publisher for source type %s", src.Type))
	}
	var payload replyPayload
	if err := json.Unmarshal(d.Payload, &payload); err != nil {
		return nil, fmt.Errorf("publish-reply payload: %w", err)
	}
	if payload.Body == "" {
		return nil, fmt.Errorf("publish-reply needs a body")
	}
	if payload.Visibility == "" {
		return nil, fmt.Errorf("publish-reply needs a visibility")
	}
	if !slices.Contains(src.WriteBack.ReplyVisibilities, payload.Visibility) {
		return nil, fmt.Errorf("source %q does not permit a %q reply (writeBack.replyVisibilities)", src.Name, payload.Visibility)
	}
	return publisher.PostReply(ctx, src, d.ExternalID, ReplyRequest{Body: payload.Body, Visibility: payload.Visibility})
}
