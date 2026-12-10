package acceptance

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ron96g/beltwise/controlplane/internal/backendreg"
	"github.com/ron96g/beltwise/controlplane/internal/services"
	"github.com/ron96g/beltwise/controlplane/internal/tokens"
	"github.com/ron96g/beltwise/controlplane/internal/tools"
)

// k1Marker is a stub runtime handler that names the endpoint it is, so a probe tells which handler answered.
func k1Marker(name string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, name) })
}

// k1AnyRun takes every token (even none) for a run's: the route-set tests probe routes, not authorization.
type k1AnyRun struct{}

func (k1AnyRun) VerifyAudience(string) (string, tokens.Audience, bool) {
	return "run-a", tokens.AudienceRun, true
}

func k1StubMux() *http.ServeMux {
	return services.NewMux(services.Handlers{ModelProxy: k1Marker("proxy"), MCP: k1Marker("mcp"), Outputs: k1Marker("outputs"),
		Workspace: k1Marker("workspace"), Export: k1Marker("export"), Events: k1Marker("events"), Result: k1Marker("result"),
		DiscussionTurns: k1Marker("turns"), DiscussionEvents: k1Marker("discussion-events"), Audiences: k1AnyRun{}})
}

// k1Cert writes a self-signed certificate for 127.0.0.1 and returns the cert/key paths and a pool trusting it.
func k1Cert(t *testing.T, dir, name string) (string, string, *x509.CertPool, tls.Certificate) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: name},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true,
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1")},
		KeyUsage:    x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	kder, _ := x509.MarshalECPrivateKey(key)
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kder})
	certFile, keyFile := filepath.Join(dir, name+".crt"), filepath.Join(dir, name+".key")
	if err := os.WriteFile(certFile, certPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyFile, keyPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(certPEM)
	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	return certFile, keyFile, pool, pair
}

// k1Serve starts the mux on a runtime listener and returns the base URL and a client for it.
func k1Serve(t *testing.T, cfg services.RuntimeListener, mux http.Handler, client *http.Client) (string, *http.Client) {
	t.Helper()
	cfg.Addr = "127.0.0.1:0"
	l, err := cfg.Listen()
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { _ = srv.Close() })
	scheme := "https"
	if cfg.Insecure {
		scheme = "http"
	}
	return scheme + "://" + l.Addr().String(), client
}

// k1Unix serves the mux on a unix socket the way the services socket is served, and returns a client for it.
func k1Unix(t *testing.T, mux http.Handler) *http.Client {
	t.Helper()
	sock := filepath.Join(os.TempDir(), "k1-"+strings.ReplaceAll(t.Name(), "/", "-")+".sock")
	_ = os.Remove(sock)
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { _ = srv.Close(); _ = os.Remove(sock) })
	return &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", sock)
	}}}
}

func k1Probe(t *testing.T, c *http.Client, base, path string) (int, string) {
	t.Helper()
	resp, err := c.Get(base + path)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

// The console, decide, write and ingress routes that must never be reachable from a runtime (SEC-15/16, S0-2).
var k1ForbiddenRoutes = []string{
	"/", "/api/v1/workitems", "/api/v1/workitems/x/restart", "/api/v1/workitems/x/rebase",
	"/api/v1/approvals/x/decision", "/api/v1/clarifications/x/answers", "/api/v1/feedback", "/api/v1/events",
	"/api/v1/status", "/api/v1/resources", "/api/v1/sources/x/sync", "/api/v1/discussions", "/api/v1/explanations",
	"/hooks/sources/x", "/healthz", "/metrics",
}

// AC-K1-1: the runtime TCP listener and the services unix socket expose the identical route set, built by one mux
// builder from one allowlist in which every route has an audience entry and which refuses to build without a guard,
// and neither serves a UI, decide, write or console route.
func TestAC_K1_1_RuntimeListenerServesExactlyTheSocketRoutes(t *testing.T) {
	want := []string{"/v1/chat/completions", "/chat/completions", "/mcp", tools.OutputsPath, "/workspace/bundle", "/export", "/run/events", "/run/result",
		"/discussion/turns", "/discussion/events", "/egress/authorize"}
	if !slices.Equal(services.Routes, want) {
		t.Fatalf("allowlist = %v, want %v", services.Routes, want)
	}
	// Every route has an audience entry: an unlisted route would admit nothing, and is a wiring bug.
	for _, path := range services.Routes {
		if len(services.RouteAudiences[path]) == 0 {
			t.Errorf("route %s has no RouteAudiences entry", path)
		}
	}
	func() {
		defer func() {
			if recover() == nil {
				t.Error("NewMux built a mux without an audience verifier")
			}
		}()
		services.NewMux(services.Handlers{})
	}()
	dir := t.TempDir()
	certFile, keyFile, pool, _ := k1Cert(t, dir, "server")
	mux := k1StubMux()
	tcpBase, tcp := k1Serve(t, services.RuntimeListener{CertFile: certFile, KeyFile: keyFile}, mux,
		&http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}}})
	unix := k1Unix(t, mux)

	for _, path := range services.Routes {
		tc, tb := k1Probe(t, tcp, tcpBase, path)
		uc, ub := k1Probe(t, unix, "http://socket", path)
		// The same answer on both transports, and the route exists (a run token may be refused by audience: 403).
		if tc == http.StatusNotFound || tc != uc || tb != ub {
			t.Errorf("%s: tcp %d %q, unix %d %q — want the same served route on both", path, tc, tb, uc, ub)
		}
	}
	for _, path := range k1ForbiddenRoutes {
		if c, _ := k1Probe(t, tcp, tcpBase, path); c != http.StatusNotFound {
			t.Errorf("runtime listener serves %s (%d), want 404", path, c)
		}
		if c, _ := k1Probe(t, unix, "http://socket", path); c != http.StatusNotFound {
			t.Errorf("services socket serves %s (%d), want 404", path, c)
		}
	}
}

// AC-K1-2: the runtime listener serves TLS by default — without a certificate it refuses to start, a plain-HTTP
// client gets no route — plain TCP only with the explicit insecure opt-in, and an optional client CA requires a client
// certificate (the mTLS seam).
func TestAC_K1_2_RuntimeListenerIsTLSByDefault(t *testing.T) {
	if _, err := (services.RuntimeListener{Addr: "127.0.0.1:0"}).Listen(); err == nil || !strings.Contains(err.Error(), "--runtime-insecure") {
		t.Fatalf("listen without a certificate: err = %v, want a refusal naming --runtime-insecure", err)
	}
	dir := t.TempDir()
	certFile, keyFile, pool, _ := k1Cert(t, dir, "server")
	base, _ := k1Serve(t, services.RuntimeListener{CertFile: certFile, KeyFile: keyFile}, k1StubMux(), nil)
	plain := "http://" + strings.TrimPrefix(base, "https://")
	// Go's TLS server answers a plain-HTTP request with 400; either that or a request error, never a route.
	if resp, err := http.Get(plain + "/mcp"); err == nil {
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("a plain-HTTP client got %d from the TLS listener, want 400 or a request error", resp.StatusCode)
		}
	}

	insecureBase, _ := k1Serve(t, services.RuntimeListener{Insecure: true}, k1StubMux(), nil)
	if c, b := k1Probe(t, http.DefaultClient, insecureBase, "/mcp"); c != http.StatusOK || b != "mcp" {
		t.Fatalf("insecure listener /mcp = %d %q", c, b)
	}

	caFile, _, _, clientPair := k1Cert(t, dir, "client")
	mtlsBase, _ := k1Serve(t, services.RuntimeListener{CertFile: certFile, KeyFile: keyFile, ClientCA: caFile}, k1StubMux(), nil)
	noCert := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}}}
	if _, err := noCert.Get(mtlsBase + "/mcp"); err == nil {
		t.Fatal("mTLS listener accepted a client without a certificate")
	}
	withCert := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, Certificates: []tls.Certificate{clientPair}}}}
	if c, b := k1Probe(t, withCert, mtlsBase, "/mcp"); c != http.StatusOK || b != "mcp" {
		t.Fatalf("mTLS listener with a client certificate /mcp = %d %q", c, b)
	}
}

type k1Outputs struct{}

func (k1Outputs) Outputs(context.Context, string) (tools.OutputStatus, error) {
	return tools.OutputStatus{Declared: []string{"plan"}, Recorded: []string{}, Missing: []string{"plan"}}, nil
}

// AC-K1-3: over the runtime TCP listener the run-scoped token check is unchanged: no or an unknown token is 401, a
// run's token answers for that run.
func TestAC_K1_3_RuntimeListenerKeepsTheRunTokenCheck(t *testing.T) {
	issuer := tokens.NewIssuer()
	token, err := issuer.Issue("run-a", tokens.Grant{Audience: tokens.AudienceRun})
	if err != nil {
		t.Fatal(err)
	}
	mux := services.NewMux(services.Handlers{ModelProxy: k1Marker("proxy"), MCP: k1Marker("mcp"),
		Outputs: &tools.OutputsHandler{Verifier: issuer, Outputs: k1Outputs{}}, Audiences: issuer.(tokens.AudienceVerifier)})
	base, c := k1Serve(t, services.RuntimeListener{Insecure: true}, mux, http.DefaultClient)
	for _, tok := range []string{"", "forged"} {
		req, _ := http.NewRequest(http.MethodGet, base+tools.OutputsPath, nil)
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		resp, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("token %q: status %d, want 401", tok, resp.StatusCode)
		}
	}
	req, _ := http.NewRequest(http.MethodGet, base+tools.OutputsPath, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var st tools.OutputStatus
	if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&st) != nil || !slices.Equal(st.Missing, []string{"plan"}) {
		t.Fatalf("valid token: status %d, outputs %+v", resp.StatusCode, st)
	}
}

// AC-K1-4: backends are chosen through a registry: a registered name builds its implementation with the shared
// config, an unknown name is refused naming the registered ones (the composition root's fake/bwrap registrations are
// proven in controlplane/cmd, TestAC_K1_4_CompositionRootRegistersFakeAndBwrap).
func TestAC_K1_4_BackendRegistryResolvesByName(t *testing.T) {
	reg := backendreg.New[string]()
	socket := "/s" // each backend's factory captures its own configuration
	reg.Register("fake", func() (string, error) { return "fake", nil })
	reg.Register("bwrap", func() (string, error) { return "bwrap@" + socket, nil })
	if got, err := reg.Build("bwrap"); err != nil || got != "bwrap@/s" {
		t.Fatalf("bwrap = %q, %v", got, err)
	}
	_, err := reg.Build("kubernetes")
	if err == nil || !strings.Contains(err.Error(), `"kubernetes"`) || !strings.Contains(err.Error(), "bwrap or fake") {
		t.Fatalf("unknown backend err = %v", err)
	}
	defer func() {
		if recover() == nil {
			t.Fatal("a duplicate registration did not panic")
		}
	}()
	reg.Register("fake", func() (string, error) { return "", nil })
}
