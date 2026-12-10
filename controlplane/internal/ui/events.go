package ui

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"
)

// The live-updates route (ADR-0133 §4): a read-only Server-Sent Events stream of small change notices, fed by the
// manager's informer cache (a Kubernetes watch) so the console re-fetches only the affected view instead of polling.
// A notice names a resource (kind, name, its work item and namespace) and carries no spec, status or secret.

// ChangeEvent is one change notice.
type ChangeEvent struct {
	Type      string `json:"type"`
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	Namespace string `json:"namespace"`
	// Item is the work item the resource belongs to (the item itself for a WorkItem), or "".
	Item string `json:"item,omitempty"`
}

// EventStream fans out change notices to subscribers. Subscribe returns a channel of notices and a cancel func that
// releases it; a slow subscriber may miss notices (they are hints to re-fetch, never the state itself).
type EventStream interface {
	Subscribe() (<-chan ChangeEvent, func())
}

// defaultHeartbeat keeps the stream's connection (and any proxy in between) alive.
const defaultHeartbeat = 15 * time.Second

// events streams change notices in the request's namespace, optionally only those of one item (`?item=`).
func (h *Handler) events(w http.ResponseWriter, r *http.Request) {
	if h.Events == nil {
		http.Error(w, "live updates are unavailable", http.StatusServiceUnavailable)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	ns, item := h.namespace(r), r.URL.Query().Get("item")
	ch, cancel := h.Events.Subscribe()
	defer cancel()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	fmt.Fprint(w, "retry: 2000\nevent: ready\ndata: {}\n\n")
	flusher.Flush()

	beat := h.Heartbeat
	if beat <= 0 {
		beat = defaultHeartbeat
	}
	ticker := time.NewTicker(beat)
	defer ticker.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
			fmt.Fprint(w, ": heartbeat\n\n")
			flusher.Flush()
		case ev, open := <-ch:
			if !open {
				return
			}
			if !matches(ev, ns, item) {
				continue
			}
			data, _ := json.Marshal(ev)
			fmt.Fprintf(w, "event: change\ndata: %s\n\n", data)
			flusher.Flush()
		}
	}
}

func matches(ev ChangeEvent, ns, item string) bool {
	if ev.Namespace != ns {
		return false
	}
	return item == "" || ev.Item == item
}
