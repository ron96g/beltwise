package discussion

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
)

// The serve-turns wire protocol (contracts/runtime-session.md, "Discussion session"): newline-delimited JSON. The
// control plane writes `{"type":"turn","turn":<id>,"conversation":<n>,"text":…}` or `{"type":"close"}` to the host's stdin; the host
// writes `{"type":"ready"}`, `{"type":"event","turn":<id>,"event":{…}}`, `{"type":"turn-end","turn":<id>,"text":…,
// "error":…}` or `{"type":"failed","message":…}` to its stdout. A line that is not a message is ignored (a library may
// log to stdout).
type wireMessage struct {
	Type         string `json:"type"`
	Turn         string `json:"turn,omitempty"`
	Conversation int    `json:"conversation,omitempty"`
	Text         string `json:"text,omitempty"`
	Error        string `json:"error,omitempty"`
	Message      string `json:"message,omitempty"`
	Event        *Event `json:"event,omitempty"`
	// History primes a relaunched host (ADR-0213); only on a turn.
	History *History `json:"history,omitempty"`
}

// maxLine bounds one protocol line from the host (an answer can be long; a turn's end carries it whole).
const maxLine = 4 << 20

// StreamHost speaks the serve-turns protocol over a host's stdin and stdout. One turn at a time.
type StreamHost struct {
	in    io.WriteCloser
	stop  func() error
	ready chan struct{}
	done  chan struct{}

	mu      sync.Mutex
	failure error
	turn    chan wireMessage
	turnMu  sync.Mutex
	closeMu sync.Once
}

// NewStreamHost reads the host's stdout until it closes; stop kills the host process.
func NewStreamHost(stdin io.WriteCloser, stdout io.Reader, stop func() error) *StreamHost {
	h := &StreamHost{in: stdin, stop: stop, ready: make(chan struct{}), done: make(chan struct{})}
	go h.read(stdout)
	return h
}

func (h *StreamHost) read(out io.Reader) {
	scanner := bufio.NewScanner(out)
	scanner.Buffer(make([]byte, 64<<10), maxLine)
	readyOnce := sync.Once{}
	for scanner.Scan() {
		var m wireMessage
		if json.Unmarshal(scanner.Bytes(), &m) != nil || m.Type == "" {
			continue
		}
		switch m.Type {
		case "ready":
			readyOnce.Do(func() { close(h.ready) })
		case "failed":
			h.fail(errors.New(m.Message))
		case "event", "turn-end":
			h.mu.Lock()
			ch := h.turn
			h.mu.Unlock()
			if ch != nil {
				ch <- m
			}
		}
	}
	h.fail(errors.New("the discussion host exited"))
	close(h.done)
}

func (h *StreamHost) fail(err error) {
	h.mu.Lock()
	if h.failure == nil {
		h.failure = err
	}
	ch := h.turn
	h.mu.Unlock()
	if ch != nil {
		select {
		case ch <- wireMessage{Type: "turn-end", Error: err.Error()}:
		default:
		}
	}
}

func (h *StreamHost) err() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.failure
}

// Ready implements Host.
func (h *StreamHost) Ready(ctx context.Context) error {
	select {
	case <-h.ready:
		return nil
	case <-h.done:
		return h.err()
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Turn implements Host.
func (h *StreamHost) Turn(ctx context.Context, t TurnRequest, emit func(Event)) (string, error) {
	turn := t.ID
	h.turnMu.Lock()
	defer h.turnMu.Unlock()
	if err := h.err(); err != nil {
		return "", err
	}
	ch := make(chan wireMessage, 64)
	h.mu.Lock()
	h.turn = ch
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		h.turn = nil
		h.mu.Unlock()
	}()
	line, _ := json.Marshal(wireMessage{Type: "turn", Turn: turn, Conversation: t.Conversation, Text: t.Text, History: t.History})
	if _, err := h.in.Write(append(line, '\n')); err != nil {
		return "", fmt.Errorf("send the turn: %w", err)
	}
	for {
		select {
		case m := <-ch:
			if m.Type == "event" && m.Event != nil {
				if m.Turn != "" && m.Turn != turn {
					continue
				}
				e := *m.Event
				e.Turn = turn
				emit(e)
				continue
			}
			if m.Type == "turn-end" && (m.Turn == "" || m.Turn == turn) {
				if m.Error != "" {
					return m.Text, errors.New(m.Error)
				}
				return m.Text, nil
			}
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
}

// Close implements Host.
func (h *StreamHost) Close() error {
	var err error
	h.closeMu.Do(func() {
		line, _ := json.Marshal(wireMessage{Type: "close"})
		_, _ = h.in.Write(append(line, '\n'))
		_ = h.in.Close()
		if h.stop != nil {
			err = h.stop()
		}
	})
	return err
}
