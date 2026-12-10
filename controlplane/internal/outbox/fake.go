package outbox

import (
	"context"
	"encoding/json"
	"sync"
)

// Fake is an in-memory Outbox for tests. It records enqueued messages and is idempotent by key, like StoreOutbox.
type Fake struct {
	mu       sync.Mutex
	messages map[string]Message
	order    []string
}

// NewFake returns an empty in-memory outbox.
func NewFake() *Fake { return &Fake{messages: map[string]Message{}} }

// Enqueue records the message; a duplicate key is a no-op (idempotent, like StoreOutbox).
func (f *Fake) Enqueue(_ context.Context, m Message) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.messages[m.Key]; ok {
		return nil
	}
	f.messages[m.Key] = m
	f.order = append(f.order, m.Key)
	return nil
}

// Messages returns the enqueued messages in enqueue order.
func (f *Fake) Messages() []Message {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]Message, 0, len(f.order))
	for _, k := range f.order {
		out = append(out, f.messages[k])
	}
	return out
}

// Get returns the message with the given key, and whether it exists.
func (f *Fake) Get(key string) (Message, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	m, ok := f.messages[key]
	return m, ok
}

// RecordingHandler is a Handler for tests: it records every delivery and returns a scripted result or error.
type RecordingHandler struct {
	// ActionName is the registry key this handler answers to.
	ActionName string
	// Result, when set, is returned by every Deliver.
	Result json.RawMessage
	// Err, when set, is returned by every Deliver.
	Err error

	mu         sync.Mutex
	deliveries []Delivery
}

// Action returns the handler's registry key.
func (h *RecordingHandler) Action() string { return h.ActionName }

// Deliver records the delivery and returns the scripted result or error.
func (h *RecordingHandler) Deliver(_ context.Context, d Delivery) (json.RawMessage, error) {
	h.mu.Lock()
	h.deliveries = append(h.deliveries, d)
	h.mu.Unlock()
	if h.Err != nil {
		return nil, h.Err
	}
	return h.Result, nil
}

// Deliveries returns a copy of the recorded deliveries.
func (h *RecordingHandler) Deliveries() []Delivery {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]Delivery(nil), h.deliveries...)
}
