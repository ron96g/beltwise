package discussion

import (
	"context"
	"errors"
	"sync"
)

// FakeLauncher starts in-process hosts that answer turns with a scripted Reply (tests; the `fake` data plane). It
// counts launches, so a test can prove a later turn reuses the warm session.
type FakeLauncher struct {
	// Reply answers one turn: the events to stream (before the end) and the full answer.
	Reply func(spec Spec, turn, text string) ([]Event, string)
	// Gate, when set, holds warm-up until it is closed (to observe Warming).
	Gate chan struct{}
	// Fail makes every launch fail with this error.
	Fail error
	// FailTurns makes the next n turns fail before the host takes them in.
	FailTurns int

	mu        sync.Mutex
	context   []string
	histories []History
	launches  int
	tokens    []string
	closed    int
}

// Launch implements Launcher.
func (f *FakeLauncher) Launch(_ context.Context, spec Spec, token string) (Host, error) {
	f.mu.Lock()
	f.launches++
	f.tokens = append(f.tokens, token)
	f.mu.Unlock()
	if f.Fail != nil {
		return nil, f.Fail
	}
	return &fakeHost{f: f, spec: spec}, nil
}

// Launches is how many hosts were launched.
func (f *FakeLauncher) Launches() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.launches
}

// Tokens are the tokens the hosts were launched with.
func (f *FakeLauncher) Tokens() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.tokens...)
}

// Context is what the agent of the last turn's conversation has seen: the turns of the current conversation.
func (f *FakeLauncher) Context() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.context...)
}

// Histories are the histories the hosts were primed with (ADR-0213), in order.
func (f *FakeLauncher) Histories() []History {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]History(nil), f.histories...)
}

// Closed is how many hosts were closed.
func (f *FakeLauncher) Closed() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.closed
}

type fakeHost struct {
	f            *FakeLauncher
	spec         Spec
	conversation int
	seen         []string
	once         sync.Once
	closed       bool
}

func (h *fakeHost) Ready(ctx context.Context) error {
	if h.f.Gate == nil {
		return nil
	}
	select {
	case <-h.f.Gate:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (h *fakeHost) Turn(_ context.Context, t TurnRequest, emit func(Event)) (string, error) {
	if h.closed {
		return "", errors.New("the host is closed")
	}
	h.f.mu.Lock()
	if h.f.FailTurns > 0 {
		h.f.FailTurns--
		h.f.mu.Unlock()
		return "", errors.New("the turn failed")
	}
	h.f.mu.Unlock()
	turn, text := t.ID, t.Text
	// A new conversation number starts a fresh context in the same host, as the real host does.
	if t.Conversation != h.conversation {
		h.conversation, h.seen = t.Conversation, nil
	}
	h.f.mu.Lock()
	if t.History != nil {
		// A primed host has the earlier turns in its context, as the real host does.
		h.f.histories = append(h.f.histories, *t.History)
		for _, e := range t.History.Entries {
			h.seen = append(h.seen, e.Text)
		}
	}
	h.seen = append(h.seen, text)
	h.f.context = append([]string(nil), h.seen...)
	h.f.mu.Unlock()
	reply := h.f.Reply
	if reply == nil {
		reply = func(Spec, string, string) ([]Event, string) { return nil, "ok: " + text }
	}
	events, answer := reply(h.spec, turn, text)
	for _, e := range events {
		emit(e)
	}
	return answer, nil
}

func (h *fakeHost) Close() error {
	h.once.Do(func() {
		h.closed = true
		h.f.mu.Lock()
		h.f.closed++
		h.f.mu.Unlock()
	})
	return nil
}
