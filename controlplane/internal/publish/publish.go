// Package publish registers the workflow publish effects (AGENTS.md rule 4, ADR-0129 §1).
//
// A stage's `publish` is a list of effects, each a registered type. The engine never switches on an effect's type
// string: it resolves the type through the registry and asks the effect to build the outbound message (the handler
// action and payload, and — for an effect that targets another source — the target source). The engine still only
// enqueues an OutboxMessage (rule 7); the outbox delivers it through its handler registry. The concrete registry is
// wired in the composition root (rule 3); Default holds the built-in types.
package publish

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
)

// Request is the context an Effect needs to build its outbound message.
type Request struct {
	// Item is the work item the effect publishes for.
	Item *factoryv1.WorkItem
	// Stage is the workflow stage that declares the effect.
	Stage string
	// Effect is the effect spec (its type, artifactRef, targetRef, draft/base).
	Effect factoryv1.PublishEffectSpec
	// Artifact is the item's newest non-superseded artifact of the effect's artifactRef, resolved by the engine; nil
	// when the effect names no artifactRef (a pullRequest publishes the item's exported commit).
	Artifact *factoryv1.Artifact
	// Checklist is the reviewer checklist (Markdown) a pull request carries: the item's manual obligations, the human
	// decisions and the AI review's verdicts (ADR-0153); empty when there is nothing to verify.
	Checklist string
}

// Message is the outbound message an effect produces: the handler action, the payload and the target source. The
// engine fills the standard envelope (the idempotency key, the namespace, the external id and the owner).
type Message struct {
	// Action names the outbox handler that delivers the message (the registry key).
	Action string
	// Payload is the handler-specific request body.
	Payload json.RawMessage
	// TargetSource, when set, is the Source the effect publishes to, overriding the item's own source.
	TargetSource string
	// Key, when set, is the message's idempotency key within the item, stable across rounds (an Expander's messages:
	// one per external target, delivered once ever). Empty means the engine's per-round key.
	Key string
}

// Expander is an Effect that produces one message per target (ADR-0161): the engine enqueues each with its own Key, so
// every target is delivered exactly once however often the stage publishes. An Expander's Build is not called.
type Expander interface {
	BuildAll(ctx context.Context, req Request) ([]Message, error)
}

// Effect builds the outbound message for one publish-effect type (rule 4). A new effect is a new Effect.
type Effect interface {
	// Type is the registry key; it must equal PublishEffectSpec.type.
	Type() string
	// Build returns the outbound message for the effect.
	Build(ctx context.Context, req Request) (Message, error)
}

// Registry resolves a publish-effect type to its Effect. It panics on a nil, unnamed or duplicate effect — a
// programming error in the composition root, caught at startup rather than at reconcile time.
type Registry struct {
	mu     sync.RWMutex
	byType map[string]Effect
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry {
	return &Registry{byType: map[string]Effect{}}
}

// Register adds an effect. It panics on a nil effect, an empty type or a duplicate type.
func (r *Registry) Register(e Effect) {
	if e == nil {
		panic("publish: Register(nil effect)")
	}
	typ := e.Type()
	if typ == "" {
		panic("publish: Register with an empty type")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.byType[typ]; ok {
		panic(fmt.Sprintf("publish: duplicate effect for type %q", typ))
	}
	r.byType[typ] = e
}

// Get returns the effect registered for a type, and whether one is registered.
func (r *Registry) Get(effectType string) (Effect, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	e, ok := r.byType[effectType]
	return e, ok
}

// Default returns a registry with the built-in publish effects registered: pullRequest (a draft PR from the item's
// exported commit), issue (a tracker ticket from an approved artifact), prReview (a pull request review from an
// approved report) and reply (a service-desk reply from an approved artifact) (ADR-0129 §1).
func Default() *Registry {
	r := NewRegistry()
	r.Register(PullRequest{})
	r.Register(Issue{})
	r.Register(Review{})
	r.Register(Reply{})
	r.Register(FeedbackReplies{})
	return r
}
