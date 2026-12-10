package outbox

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
)

// Delivery is a message the controller resolved for a handler: the source, the external target and the payload.
type Delivery struct {
	// Namespace is the message's namespace.
	Namespace string
	// SourceRef is the Source definition's name (empty for a source-less effect).
	SourceRef string
	// ExternalID is the external item the effect targets.
	ExternalID string
	// Action is the handler's registry key.
	Action string
	// Payload is the handler-specific request body.
	Payload json.RawMessage
	// Owner is the name of the message's controlling owner (the work item that enqueued it), when it has one.
	Owner string
}

// Handler delivers one outbox action. One handler is registered per action (AGENTS.md rule 4); the core never
// switches on an action string.
type Handler interface {
	// Action is the registry key; it must equal OutboxMessage.spec.action.
	Action() string
	// Deliver performs the effect and returns the handler's result (nil when there is none).
	Deliver(ctx context.Context, d Delivery) (json.RawMessage, error)
}

// Registry holds the handlers by action. It is the single place actions are resolved; the core never switches on an
// action string (rule 4).
type Registry struct {
	mu       sync.RWMutex
	handlers map[string]Handler
}

// NewRegistry returns an empty handler registry.
func NewRegistry() *Registry {
	return &Registry{handlers: map[string]Handler{}}
}

// Register adds a handler. It panics on a nil handler or a duplicate action: both are programming errors in the
// composition root, caught at startup rather than at delivery time.
func (r *Registry) Register(h Handler) {
	if h == nil {
		panic("outbox: Register(nil handler)")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	action := h.Action()
	if action == "" {
		panic("outbox: Register with an empty action")
	}
	if _, ok := r.handlers[action]; ok {
		panic(fmt.Sprintf("outbox: duplicate handler for action %q", action))
	}
	r.handlers[action] = h
}

// Get returns the handler for an action, and whether one is registered.
func (r *Registry) Get(action string) (Handler, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	h, ok := r.handlers[action]
	return h, ok
}
