// Package outbox is the control plane's outbound-effect boundary (ADR-0104, AGENTS.md rule 7).
//
// A reconciler never calls a connector directly: it enqueues a Message through the Outbox port. The OutboxMessage
// controller then delivers the message through a registered Handler (the Registry). The concrete store (StoreOutbox)
// is wired only in the composition root (rule 3).
package outbox

import (
	"context"
	"encoding/json"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Message is one outbound effect to enqueue. Key is the idempotency key: the OutboxMessage is named after it, so
// enqueuing the same key twice is a no-op (ADR-0104 §1).
type Message struct {
	// Key is the idempotency key and the OutboxMessage name.
	Key string
	// Namespace is where the message lives.
	Namespace string
	// Source is the Source the effect targets (the Source definition's name); empty for a source-less effect.
	Source string
	// ExternalID is the external item the effect targets (e.g. an issue or change request number).
	ExternalID string
	// Action names the handler that delivers the message (the registry key).
	Action string
	// Payload is the handler-specific request body.
	Payload json.RawMessage
	// Stage, when set, is the workflow stage whose publish effect enqueued the message (labelled LabelStage), so a
	// failed publication names the stage to restart even after the item moved on (ADR-0172).
	Stage string
	// Owner, when set, is the resource that owns the message (drives cascade GC).
	Owner *metav1.OwnerReference
}

// Outbox enqueues an outbound effect. Implementations: StoreOutbox (OutboxMessage resources), Fake (tests).
type Outbox interface {
	Enqueue(ctx context.Context, m Message) error
}
