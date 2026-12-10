package source

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/ron96g/beltwise/controlplane/internal/outbox"
)

// IssueHandler is the `publish-issue` outbox action: it resolves the message's Source and creates one issue from the
// payload through the source type's registered IssuePublisher (ADR-0084, ADR-0129 §1). It is the one place an issue
// publish effect is delivered, so the engine only ever enqueues (rule 7). The source's `writeBack.issues` permits it.
type IssueHandler struct {
	// Sources resolves the Source definition the message targets.
	Sources Resolver
	// Connectors resolves the source type's IssuePublisher.
	Connectors *Registry
}

// Action is the registry key; it equals OutboxMessage.spec.action for an issue publish effect.
func (h *IssueHandler) Action() string { return "publish-issue" }

// issuePayload is the handler-specific request body the engine enqueues.
type issuePayload struct {
	// Title is the issue's title.
	Title string `json:"title"`
	// Body is the issue's description (Markdown).
	Body string `json:"body"`
}

// Deliver creates the issue through the connector and returns its result.
func (h *IssueHandler) Deliver(ctx context.Context, d outbox.Delivery) (json.RawMessage, error) {
	if d.SourceRef == "" {
		return nil, fmt.Errorf("publish-issue needs a source")
	}
	src, err := h.Sources.Resolve(ctx, d.SourceRef)
	if err != nil {
		return nil, err
	}
	publisher, ok := h.Connectors.IssuePublisher(src.Type)
	if !ok {
		return nil, outbox.Permanent(fmt.Errorf("source type %q cannot create issues", src.Type))
	}
	var payload issuePayload
	if err := json.Unmarshal(d.Payload, &payload); err != nil {
		return nil, fmt.Errorf("publish-issue payload: %w", err)
	}
	if payload.Title == "" {
		return nil, fmt.Errorf("publish-issue needs a title")
	}
	return publisher.CreateIssue(ctx, src, IssueRequest{Title: payload.Title, Body: payload.Body})
}
