package egress

import (
	"context"
	"errors"
	"sync"
)

// ErrUnauthorized is an unknown, expired or wrong-audience proxy credential (the proxy answers 407).
var ErrUnauthorized = errors.New("egress: unknown proxy credentials")

// Authorizer is the proxy's one port: it asks whether the caller identified by token may open req. The proxy depends
// on nothing else of the control plane (ADR-0202 §2).
type Authorizer interface {
	Authorize(ctx context.Context, token string, req Request) (Decision, error)
}

// Grant is what a subject (a check's egress identity) may reach, and where its decisions are recorded.
type Grant struct {
	Allow Allowlist
	// RecordKey is the observed record the decisions go to (the CheckRun's live log).
	RecordKey string
}

// Granter registers and drops a subject's grant (the backend that starts the pod).
type Granter interface {
	Grant(subject string, g Grant)
	Revoke(subject string)
}

// GrantLookup reads a subject's grant (the authorize route).
type GrantLookup interface {
	Lookup(subject string) (Grant, bool)
}

// Grants is the in-memory grant table. A restarted manager rebuilds it at startup from the live checks' egress token
// Secrets (which carry the allowlist), before any check is polled again, and re-registers a reattached check's grant.
type Grants struct {
	// OnRevoke is told the revoked grant (the authorize handler drops its per-check record counter); optional.
	OnRevoke func(Grant)

	mu sync.Mutex
	m  map[string]Grant
}

func (g *Grants) Grant(subject string, gr Grant) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.m == nil {
		g.m = map[string]Grant{}
	}
	g.m[subject] = gr
}

func (g *Grants) Revoke(subject string) {
	g.mu.Lock()
	gr, ok := g.m[subject]
	delete(g.m, subject)
	g.mu.Unlock()
	if ok && g.OnRevoke != nil {
		g.OnRevoke(gr)
	}
}

func (g *Grants) Lookup(subject string) (Grant, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	gr, ok := g.m[subject]
	return gr, ok
}
