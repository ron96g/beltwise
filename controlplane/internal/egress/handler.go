package egress

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/netip"
	"sync"
)

// AuthorizePath is the runtime-facing route the proxy asks (ADR-0202 §2): never on the UI listener.
const AuthorizePath = "/egress/authorize"

// MaxRecorded bounds the decisions recorded per subject; later ones are counted, not recorded.
const MaxRecorded = 500

// Subjects resolves a token to its subject (tokens.Issuer satisfies it).
type Subjects interface {
	Verify(token string) (string, bool)
}

// Recorder is the observed record the decisions go to (transcript.Writer satisfies it).
type Recorder interface {
	Observe(ctx context.Context, run, role, content string) error
}

// Handler serves AuthorizePath: it resolves the caller's egress token to its subject's grant, decides the connection
// and records the decision against the subject. The route guard has already checked the token's audience.
type Handler struct {
	Subjects Subjects
	Grants   GrantLookup
	Recorder Recorder
	// Blocked are extra ranges (the cluster's pod and service CIDRs) no allowlisted host may resolve to.
	Blocked []netip.Prefix

	mu     sync.Mutex
	counts map[string]int
}

func bearer(r *http.Request) string {
	const p = "Bearer "
	if h := r.Header.Get("Authorization"); len(h) > len(p) && h[:len(p)] == p {
		return h[len(p):]
	}
	return ""
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	subject, ok := h.Subjects.Verify(bearer(r))
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	var req Request
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	grant, granted := h.Grants.Lookup(subject)
	var d Decision
	if !granted {
		d = Decision{Reason: "no egress is granted to this sandbox"}
	} else {
		d = Decide(grant.Allow, req, h.Blocked)
	}
	h.record(r.Context(), grant.RecordKey, req, d)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(d)
}

// record writes one bounded line per decision: the target and the verdict, never a credential.
func (h *Handler) record(ctx context.Context, key string, req Request, d Decision) {
	if h.Recorder == nil || key == "" {
		return
	}
	h.mu.Lock()
	if h.counts == nil {
		h.counts = map[string]int{}
	}
	h.counts[key]++
	n := h.counts[key]
	h.mu.Unlock()
	if n > MaxRecorded+1 {
		return
	}
	line := ""
	switch {
	case n == MaxRecorded+1:
		line = fmt.Sprintf("[egress] more than %d connections; further decisions are not recorded\n", MaxRecorded)
	case d.Allowed:
		line = fmt.Sprintf("[egress] allowed %s:%d\n", clipHost(req.Host), req.Port)
	default:
		line = fmt.Sprintf("[egress] refused %s:%d: %s\n", clipHost(req.Host), req.Port, d.Reason)
	}
	_ = h.Recorder.Observe(ctx, key, "egress", line)
}

// Forget drops a revoked grant's record counter, so the table holds only live checks.
func (h *Handler) Forget(g Grant) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.counts, g.RecordKey)
}

// Tracked is the number of record counters held (tests).
func (h *Handler) Tracked() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.counts)
}

func clipHost(h string) string {
	if len(h) > 253 {
		return h[:253] + "…"
	}
	return h
}
