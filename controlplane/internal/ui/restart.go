package ui

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
)

// The restart route (ADR-0133): the console's fourth write route. A human asks the engine to re-enter a stage; the
// route writes only WorkItem.spec.restart (a human's input, rule 5) through the narrow Restarter port, and the engine
// handles it exactly once. It never approves, decides or answers a gate (rule 8): a restart supersedes the open gates of
// the restarted stages, so it can only send work back, never forward past a human. It lives on the UI listener only
// (SEC-15/16).

// Restarter requests a restart of a work item from a stage (empty: the first stage) and, optionally, a step of it
// (ADR-0138), and returns the request's id. It
// is the narrow behaviour the handler needs (ISP, AGENTS.md rule 1).
type Restarter interface {
	Restart(ctx context.Context, namespace, item, stage, step string) (id string, err error)
}

// ErrItemNotFound and ErrUnknownStage are the Restarter's client errors (404 and 400).
var (
	ErrItemNotFound = errors.New("work item not found")
	ErrUnknownStage = errors.New("unknown stage")
	ErrUnknownStep  = errors.New("unknown step")
)

// restartItem returns the item name in `/api/v1/workitems/{name}/restart`, or "" when the path is not that shape.
func restartItem(path string) string {
	if !strings.HasPrefix(path, "/api/v1/workitems/") || !strings.HasSuffix(path, "/restart") {
		return ""
	}
	name := strings.TrimSuffix(strings.TrimPrefix(path, "/api/v1/workitems/"), "/restart")
	if name == "" || strings.Contains(name, "/") {
		return ""
	}
	return name
}

// restart writes the item's restart request. An empty body restarts from the first stage.
func (h *Handler) restart(w http.ResponseWriter, r *http.Request, name string) {
	if h.Restart == nil {
		http.Error(w, "the restart route is unavailable", http.StatusServiceUnavailable)
		return
	}
	var body struct {
		Stage string `json:"stage"`
		Step  string `json:"step"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&body); err != nil && !errors.Is(err, io.EOF) {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	stage, step := strings.TrimSpace(body.Stage), strings.TrimSpace(body.Step)
	if step != "" && stage == "" {
		http.Error(w, "a restart step requires a stage", http.StatusBadRequest)
		return
	}
	id, err := h.Restart.Restart(r.Context(), h.namespace(r), name, stage, step)
	switch {
	case errors.Is(err, ErrItemNotFound):
		http.NotFound(w, r)
		return
	case errors.Is(err, ErrUnknownStage), errors.Is(err, ErrUnknownStep):
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	case errors.Is(err, ErrConflict):
		http.Error(w, err.Error(), http.StatusConflict)
		return
	case err != nil:
		internalError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(struct {
		ID    string `json:"id"`
		Stage string `json:"stage,omitempty"`
		Step  string `json:"step,omitempty"`
	}{ID: id, Stage: stage, Step: step})
}
