package publish

import (
	"context"
	"encoding/json"
	"fmt"
)

// Reply is the built-in `reply` effect (ADR-0070, ADR-0129 §1): it posts the item's approved `customer-response` artifact
// (its `artifactRef`) to the service desk through the outbox (`publish-reply`). The engine enqueues it only after the
// effect's `reviewStage` human gate approved, and it targets `targetRef` (else the item's own source). The artifact is
// the customer reply as Markdown; the payload carries `{body, visibility}`, and the handler checks the visibility against
// the source's `writeBack.replyVisibilities`.
type Reply struct{}

// Type is the registry key; it equals PublishEffectSpec.type.
func (Reply) Type() string { return "reply" }

// publicVisibility is the visibility a customer reply is posted with by default: it is written to be posted on the
// ticket for the requester. The source's `writeBack.replyVisibilities` gates whether that is permitted (the handler
// checks it); a source that also allows an `internal` note would take a later effect variant that names it.
const publicVisibility = "public"

// Build produces the `publish-reply` message from the resolved artifact. The artifact is the customer reply (Markdown),
// carried as the payload's body alongside the visibility the reply is posted with.
func (Reply) Build(_ context.Context, req Request) (Message, error) {
	if req.Artifact == nil {
		return Message{}, fmt.Errorf("publish effect reply at stage %q needs artifact %q, which the item has not produced", req.Stage, req.Effect.ArtifactRef)
	}
	body := req.Artifact.Spec.Content
	if body == "" {
		return Message{}, fmt.Errorf("publish effect reply: artifact %q is empty", req.Artifact.Name)
	}
	payload, err := json.Marshal(map[string]string{"body": body, "visibility": publicVisibility})
	if err != nil {
		return Message{}, err
	}
	return Message{Action: "publish-reply", Payload: payload, TargetSource: derefName(req.Effect.TargetRef)}, nil
}
