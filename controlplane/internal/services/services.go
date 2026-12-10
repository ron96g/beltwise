// Package services builds the runtime-facing surface the data plane calls (ADR-0080 §4/§5): the model proxy, the
// scoped tool surface (MCP) and the recorded-outputs query. One mux builder serves every transport — the services unix
// socket (bwrap) and the runtime TCP listener (ADR-0187 §1) — so the route allowlist is one list in code. The UI,
// decide and write routes never live here (SEC-15/16).
package services

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"

	"github.com/ron96g/beltwise/controlplane/internal/egress"
	"github.com/ron96g/beltwise/controlplane/internal/tokens"
	"github.com/ron96g/beltwise/controlplane/internal/tools"
)

// Handlers are the runtime-facing endpoints. Each checks the run-scoped token itself.
type Handlers struct {
	// ModelProxy serves the chat completions endpoint (and its unversioned alias).
	ModelProxy http.Handler
	// MCP is the scoped tool surface (ADR-0119).
	MCP http.Handler
	// Outputs answers which declared outputs a run has recorded (ADR-0176 §2).
	Outputs http.Handler
	// Workspace serves the run's workspace bundle to a runner pod (ADR-0187 §3).
	Workspace http.Handler
	// Export receives the run's export bundle from a runner pod (ADR-0187 §4).
	Export http.Handler
	// Events and Result receive a runner pod's reported events and its result (ADR-0187, Resolved question 10).
	Events http.Handler
	Result http.Handler
	// DiscussionTurns and DiscussionEvents carry a discussion pod's turns and answers (ADR-0187 Resolved question 7).
	DiscussionTurns  http.Handler
	DiscussionEvents http.Handler
	// EgressAuthorize answers the egress proxy whether a sandbox may open a connection (ADR-0202).
	EgressAuthorize http.Handler
	// Audiences guards every route by RouteAudiences: a token of another audience is refused (403) before the handler,
	// and a route without an entry admits nothing (ADR-0187 Resolved question 14). Required.
	Audiences tokens.AudienceVerifier
}

// RouteAudiences is the route matrix: which token audiences each runtime-facing route accepts. A check token only
// fetches its workspace bundle; every other route is a run's.
var RouteAudiences = map[string][]tokens.Audience{
	"/v1/chat/completions": {tokens.AudienceRun, tokens.AudienceChat, tokens.AudienceExplain, tokens.AudienceDiscussion},
	"/chat/completions":    {tokens.AudienceRun, tokens.AudienceChat, tokens.AudienceExplain, tokens.AudienceDiscussion},
	"/mcp":                 {tokens.AudienceRun, tokens.AudienceDiscussion},
	tools.OutputsPath:      {tokens.AudienceRun},
	WorkspacePath:          {tokens.AudienceRun, tokens.AudienceCheck, tokens.AudienceDiscussion},
	ExportPath:             {tokens.AudienceRun},
	EventsPath:             {tokens.AudienceRun},
	ResultPath:             {tokens.AudienceRun},
	DiscussionTurnsPath:    {tokens.AudienceDiscussion},
	DiscussionEventsPath:   {tokens.AudienceDiscussion},
	egress.AuthorizePath:   {tokens.AudienceEgress},
}

// guard refuses a request whose token is unknown (401) or of an audience the route does not accept (403).
func guard(route string, v tokens.AudienceVerifier, next http.Handler) http.Handler {
	allowed := map[tokens.Audience]bool{}
	for _, a := range RouteAudiences[route] {
		allowed[a] = true
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, audience, ok := v.VerifyAudience(tokens.Bearer(r))
		if !ok {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if !allowed[audience] {
			http.Error(w, fmt.Sprintf("a %s token may not use %s", audience, route), http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// WorkspacePath and ExportPath are the runtime-facing routes a runner pod uses instead of a shared filesystem.
const (
	WorkspacePath = "/workspace/bundle"
	ExportPath    = "/export"
	EventsPath    = "/run/events"
	ResultPath    = "/run/result"
)

// Routes is the allowlist: every path a runtime-facing transport serves, and nothing else.
var Routes = []string{"/v1/chat/completions", "/chat/completions", "/mcp", tools.OutputsPath, WorkspacePath, ExportPath, EventsPath, ResultPath,
	DiscussionTurnsPath, DiscussionEventsPath, egress.AuthorizePath}

// NewMux builds the runtime-facing mux from the allowlist. Every transport uses it. Without an audience verifier it
// refuses to build (a wiring bug): the route guard is never optional.
func NewMux(h Handlers) *http.ServeMux {
	if h.Audiences == nil {
		panic("services.NewMux: no audience verifier; the runtime routes are always guarded (ADR-0187 Q14)")
	}
	byRoute := map[string]http.Handler{
		"/v1/chat/completions": h.ModelProxy,
		"/chat/completions":    h.ModelProxy,
		"/mcp":                 h.MCP,
		tools.OutputsPath:      h.Outputs,
		WorkspacePath:          h.Workspace,
		ExportPath:             h.Export,
		EventsPath:             h.Events,
		ResultPath:             h.Result,
		DiscussionTurnsPath:    h.DiscussionTurns,
		DiscussionEventsPath:   h.DiscussionEvents,
		egress.AuthorizePath:   h.EgressAuthorize,
	}
	mux := http.NewServeMux()
	for _, r := range Routes {
		handler := byRoute[r]
		if handler == nil {
			// A route the selected backend does not use still belongs to the allowlist; it answers 404.
			handler = http.NotFoundHandler()
		}
		handler = guard(r, h.Audiences, handler)
		mux.Handle(r, handler)
	}
	return mux
}

// RuntimeListener configures the runtime TCP listener (ADR-0187 §1). TLS is the default; Insecure opts out
// explicitly (kind/dev). The certificate and key are files mounted from a Secret (rule 16: never a value in a
// resource or a flag). ClientCA is the optional mTLS seam: when set, a client certificate signed by it is required.
type RuntimeListener struct {
	Addr     string
	CertFile string
	KeyFile  string
	ClientCA string
	Insecure bool
}

// Listen opens the listener: TLS unless Insecure, refusing a TLS configuration without a certificate.
func (r RuntimeListener) Listen() (net.Listener, error) {
	if r.Addr == "" {
		return nil, errors.New("the runtime listener needs an address")
	}
	if r.Insecure {
		return net.Listen("tcp", r.Addr)
	}
	cfg, err := r.TLSConfig()
	if err != nil {
		return nil, err
	}
	return tls.Listen("tcp", r.Addr, cfg)
}

// TLSConfig loads the server certificate and, when set, the client CA.
func (r RuntimeListener) TLSConfig() (*tls.Config, error) {
	if r.CertFile == "" || r.KeyFile == "" {
		return nil, errors.New("the runtime listener serves TLS: set --runtime-tls-cert and --runtime-tls-key (mounted from a Secret), or --runtime-insecure for dev")
	}
	cert, err := tls.LoadX509KeyPair(r.CertFile, r.KeyFile)
	if err != nil {
		return nil, fmt.Errorf("runtime listener certificate: %w", err)
	}
	cfg := &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{cert}}
	if r.ClientCA != "" {
		pem, err := os.ReadFile(r.ClientCA)
		if err != nil {
			return nil, fmt.Errorf("runtime listener client CA: %w", err)
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			return nil, errors.New("runtime listener client CA: no certificate found")
		}
		cfg.ClientCAs = pool
		cfg.ClientAuth = tls.RequireAndVerifyClientCert
	}
	return cfg, nil
}
