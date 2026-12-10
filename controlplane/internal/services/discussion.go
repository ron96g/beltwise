package services

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/ron96g/beltwise/controlplane/internal/runtime"
)

// The discussion turn routes (ADR-0187 Resolved question 7): a discussion pod pulls its turns and pushes its answer
// over the runtime listener, egress only, with its discussion-audience token.
const (
	DiscussionTurnsPath  = "/discussion/turns"
	DiscussionEventsPath = "/discussion/events"
	// maxDiscussionBatch bounds one posted batch of protocol lines.
	maxDiscussionBatch = 8 << 20
	// longPoll is how long a turns request waits for the next line.
	longPoll = 25 * time.Second
)

// DiscussionTurns bridges a discussion pod's routes to its session (ISP: only these two routes need it). Errors:
// runtime.ErrSessionClosed (410), runtime.ErrTooLarge (413).
type DiscussionTurns interface {
	NextTurn(ctx context.Context, subject string, after int, wait time.Duration) (int, []byte, error)
	PostEvents(subject string, from int, lines [][]byte) error
}

// TurnLine is the answer of GET DiscussionTurnsPath: the control line (turn or close) and its sequence number.
type TurnLine struct {
	Seq     int             `json:"seq"`
	Message json.RawMessage `json:"message"`
}

// DiscussionTurnsHandler serves GET DiscussionTurnsPath?after=N: the next control line after N (200), none within the
// long-poll window (204), or 410 when the session is closed — the pod then ends. Re-asking with the same N returns the
// same line, so a lost answer is never a lost or duplicated turn.
type DiscussionTurnsHandler struct {
	Verifier Verifier
	Turns    DiscussionTurns
	// Wait overrides the long-poll window (tests); zero is 25 s.
	Wait time.Duration
}

func (h *DiscussionTurnsHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	subject, ok := authorize(w, r, h.Verifier, http.MethodGet)
	if !ok {
		return
	}
	after, err := strconv.Atoi(r.URL.Query().Get("after"))
	if err != nil || after < 0 {
		http.Error(w, "after must be a sequence number", http.StatusBadRequest)
		return
	}
	wait := h.Wait
	if wait <= 0 {
		wait = longPoll
	}
	seq, line, err := h.Turns.NextTurn(r.Context(), subject, after, wait)
	switch {
	case errors.Is(err, runtime.ErrSessionClosed):
		http.Error(w, err.Error(), http.StatusGone)
	case err != nil:
		http.Error(w, "turns unavailable", http.StatusInternalServerError)
	case line == nil:
		w.WriteHeader(http.StatusNoContent)
	default:
		w.Header().Set("content-type", "application/json")
		_ = json.NewEncoder(w).Encode(TurnLine{Seq: seq, Message: line})
	}
}

// EventsBatchLines is the body of POST DiscussionEventsPath: the host's protocol lines numbered from From.
type EventsBatchLines struct {
	From     int               `json:"from"`
	Messages []json.RawMessage `json:"messages"`
}

// DiscussionEventsHandler serves POST DiscussionEventsPath: a bounded batch of the host's protocol lines, appended in
// sequence (a retried batch is idempotent); 410 when the session is closed, 413 beyond the bounds.
type DiscussionEventsHandler struct {
	Verifier Verifier
	Turns    DiscussionTurns
}

func (h *DiscussionEventsHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	subject, ok := authorize(w, r, h.Verifier, http.MethodPost)
	if !ok {
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxDiscussionBatch+1))
	if err != nil {
		http.Error(w, "unreadable batch", http.StatusBadRequest)
		return
	}
	if len(body) > maxDiscussionBatch {
		http.Error(w, runtime.ErrTooLarge.Error(), http.StatusRequestEntityTooLarge)
		return
	}
	var batch EventsBatchLines
	if err := json.Unmarshal(body, &batch); err != nil || batch.From < 1 {
		http.Error(w, `malformed batch: want {"from":n,"messages":[…]}`, http.StatusBadRequest)
		return
	}
	lines := make([][]byte, len(batch.Messages))
	for i, m := range batch.Messages {
		lines[i] = m
	}
	switch err := h.Turns.PostEvents(subject, batch.From, lines); {
	case errors.Is(err, runtime.ErrSessionClosed):
		http.Error(w, err.Error(), http.StatusGone)
	case errors.Is(err, runtime.ErrTooLarge):
		http.Error(w, err.Error(), http.StatusRequestEntityTooLarge)
	case err != nil:
		http.Error(w, "not stored", http.StatusInternalServerError)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}
