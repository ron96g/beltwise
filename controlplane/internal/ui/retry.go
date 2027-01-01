package ui

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
)

// The retry route (ADR-0178 §2): a human asks the engine to retry one Unit (and its downstream Units) or one failed
// step of the item's current stage. It writes only WorkItem.spec.retry (a human's input, rule 5) through the narrow
// Retrier port; the engine handles it exactly once. It lives on the UI listener only (SEC-15/16) and writes no gate,
// approval or publication decision (rule 8).

// Retrier requests a retry of one Unit or one step of a work item and returns the request's id. It is the narrow
// behaviour the handler needs (ISP, AGENTS.md rule 1).
type Retrier interface {
	Retry(ctx context.Context, namespace, item, unit, step string) (id string, err error)
}

// ErrUnknownUnit is the Retrier's client error for a Unit the item's manifest does not declare (400).
var ErrUnknownUnit = errors.New("unknown unit")

// retryItem returns the item name in `/api/v1/workitems/{name}/retry`, or "" when the path is not that shape.
func retryItem(path string) string {
	if !strings.HasPrefix(path, "/api/v1/workitems/") || !strings.HasSuffix(path, "/retry") {
		return ""
	}
	name := strings.TrimSuffix(strings.TrimPrefix(path, "/api/v1/workitems/"), "/retry")
	if name == "" || strings.Contains(name, "/") {
		return ""
	}
	return name
}

// retry writes the item's retry request: exactly one of unit or step.
func (h *Handler) retry(w http.ResponseWriter, r *http.Request, name string) {
	if h.Retry == nil {
		http.Error(w, "the retry route is unavailable", http.StatusServiceUnavailable)
		return
	}
	var body struct {
		Unit string `json:"unit"`
		Step string `json:"step"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&body); err != nil && !errors.Is(err, io.EOF) {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	unit, step := strings.TrimSpace(body.Unit), strings.TrimSpace(body.Step)
	if (unit == "") == (step == "") {
		http.Error(w, "a retry names exactly one of unit or step", http.StatusBadRequest)
		return
	}
	id, err := h.Retry.Retry(r.Context(), h.namespace(r), name, unit, step)
	switch {
	case errors.Is(err, ErrItemNotFound):
		http.NotFound(w, r)
		return
	case errors.Is(err, ErrUnknownUnit), errors.Is(err, ErrUnknownStep), errors.Is(err, ErrUnknownStage):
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
		ID   string `json:"id"`
		Unit string `json:"unit,omitempty"`
		Step string `json:"step,omitempty"`
	}{ID: id, Unit: unit, Step: step})
}
