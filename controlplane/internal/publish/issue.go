package publish

import (
	"context"
	"encoding/json"
	"fmt"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
)

// Issue is the built-in `issue` effect (ADR-0084, ADR-0129 §1): it creates one tracker ticket from an approved
// artifact (its `artifactRef`, e.g. `ticket-draft`) through the outbox (`publish-issue`). The engine enqueues it only
// after the effect's `reviewStage` human gate approved, and it targets `targetRef` (else the item's own source).
type Issue struct{}

// Type is the registry key; it equals PublishEffectSpec.type.
func (Issue) Type() string { return "issue" }

// Build produces the `publish-issue` message from the resolved artifact. The artifact is the `{title, body}` JSON
// document the product owner wrote (ADR-0084 §1).
func (Issue) Build(_ context.Context, req Request) (Message, error) {
	if req.Artifact == nil {
		return Message{}, fmt.Errorf("publish effect issue at stage %q needs artifact %q, which the item has not produced", req.Stage, req.Effect.ArtifactRef)
	}
	var draft struct {
		Title string `json:"title"`
		Body  string `json:"body"`
	}
	if err := json.Unmarshal([]byte(req.Artifact.Spec.Content), &draft); err != nil {
		return Message{}, fmt.Errorf("publish effect issue: artifact %q is not a {title, body} JSON document: %w", req.Artifact.Name, err)
	}
	if draft.Title == "" {
		return Message{}, fmt.Errorf("publish effect issue: artifact %q has no title", req.Artifact.Name)
	}
	payload, err := json.Marshal(map[string]string{"title": draft.Title, "body": draft.Body})
	if err != nil {
		return Message{}, err
	}
	return Message{Action: "publish-issue", Payload: payload, TargetSource: derefName(req.Effect.TargetRef)}, nil
}

// derefName returns a LocalRef's name, or "" when the ref is unset.
func derefName(ref *factoryv1.LocalRef) string {
	if ref == nil {
		return ""
	}
	return ref.Name
}
