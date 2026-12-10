package ui

import (
	"net/http"
	"strings"
)

// The source-sync route (ADR-0131): the console's third write route. It triggers a configured Source's sync through the
// narrow SyncTrigger port, so the console can import a source's items on demand (the poller is off by default). It
// creates new WorkItems (the syncer is the anti-corruption layer, ADR-0104 §4) and never approves, decides, answers a
// gate or moves an existing item (AGENTS.md rule 8). It lives on the UI listener only (SEC-15/16).

// syncPrefix is the fixed prefix of the sync route's path.
const syncPrefix = "/api/v1/sources/"

// syncSourceName returns the source name in `/api/v1/sources/{name}/sync`, or "" when the path is not exactly that shape
// (so `/api/v1/sources/a/b/sync` and `/api/v1/sources//sync` never resolve).
func syncSourceName(path string) string {
	if !strings.HasPrefix(path, syncPrefix) || !strings.HasSuffix(path, "/sync") {
		return ""
	}
	name := strings.TrimSuffix(strings.TrimPrefix(path, syncPrefix), "/sync")
	if name == "" || strings.Contains(name, "/") {
		return ""
	}
	return name
}

// syncSource triggers a source sync and reports how many WorkItems were created and updated. When the port is nil the
// route is unavailable (503); an unknown source or a source with no registered fetcher is a 4xx carrying the syncer's
// message; success returns `{"created":N,"updated":M}`.
func (h *Handler) syncSource(w http.ResponseWriter, r *http.Request, name string) {
	if h.Sync == nil {
		http.Error(w, "the sync route is unavailable", http.StatusServiceUnavailable)
		return
	}
	created, updated, err := h.Sync.Sync(r.Context(), name)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, struct {
		Created int `json:"created"`
		Updated int `json:"updated"`
	}{Created: created, Updated: updated})
}
