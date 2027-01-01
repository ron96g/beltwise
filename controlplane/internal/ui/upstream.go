package ui

import (
	"context"
	"errors"
	"net/http"
	"strings"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
)

// The source-freshness routes (ADR-0141): refresh one item from its source (record what the source reports now, never
// moving the pinned revision) and re-review at the latest revision (a human's explicit decision). UI listener only,
// spec-only (rule 8, SEC-15/16).

// The upstream routes' additional failures (ADR-0186 §2): a failed source fetch (502) and an unavailable port (503).
var (
	ErrUpstream    = errors.New("upstream error")
	ErrUnavailable = errors.New("unavailable")
)

// RefreshResult is what a per-item refresh observed.
type RefreshResult struct {
	Revision string                   `json:"revision"`
	Latest   *factoryv1.UpstreamState `json:"latest,omitempty"`
	Changed  bool                     `json:"changed"`
}

// ItemRefresher re-fetches one item from its source and records the observed upstream state.
type ItemRefresher interface {
	Refresh(ctx context.Context, namespace, item string) (RefreshResult, error)
}

// Rebaser re-pins an item at its source's latest revision and restarts it from its first stage.
type Rebaser interface {
	Rebase(ctx context.Context, namespace, item string) (RebaseResult, error)
}

// RebaseResult is the re-pin a rebase performed.
type RebaseResult struct {
	From    string `json:"from"`
	To      string `json:"to"`
	Restart string `json:"restart"`
}

// itemAction returns the item in `/api/v1/workitems/{name}/{action}`.
func itemAction(path, action string) string {
	suffix := "/" + action
	if !strings.HasPrefix(path, "/api/v1/workitems/") || !strings.HasSuffix(path, suffix) {
		return ""
	}
	name := strings.TrimSuffix(strings.TrimPrefix(path, "/api/v1/workitems/"), suffix)
	if name == "" || strings.Contains(name, "/") {
		return ""
	}
	return name
}

func (h *Handler) refreshItem(w http.ResponseWriter, r *http.Request, name string) {
	if h.Refresher == nil {
		http.Error(w, "the refresh route is unavailable", http.StatusServiceUnavailable)
		return
	}
	res, err := h.Refresher.Refresh(r.Context(), h.namespace(r), name)
	h.writeUpstreamResult(w, r, err, res)
}

func (h *Handler) rebaseItem(w http.ResponseWriter, r *http.Request, name string) {
	if h.Rebaser == nil {
		http.Error(w, "the re-review route is unavailable", http.StatusServiceUnavailable)
		return
	}
	res, err := h.Rebaser.Rebase(r.Context(), h.namespace(r), name)
	h.writeUpstreamResult(w, r, err, res)
}

func (h *Handler) writeUpstreamResult(w http.ResponseWriter, r *http.Request, err error, ok any) {
	switch {
	case errors.Is(err, ErrNotFound):
		http.Error(w, err.Error(), http.StatusNotFound)
	case errors.Is(err, ErrConflict):
		http.Error(w, err.Error(), http.StatusConflict)
	case errors.Is(err, ErrInvalid):
		http.Error(w, err.Error(), http.StatusBadRequest)
	case errors.Is(err, ErrUpstream):
		http.Error(w, err.Error(), http.StatusBadGateway)
	case errors.Is(err, ErrUnavailable):
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
	case err != nil:
		internalError(w, r, err)
	default:
		writeJSON(w, ok)
	}
}
