package proxy

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ron96g/beltwise/controlplane/internal/secret"

	"github.com/ron96g/beltwise/controlplane/internal/modelprovider"
	"github.com/ron96g/beltwise/controlplane/internal/tokens"
	"github.com/ron96g/beltwise/controlplane/internal/transcript"
)

// staticProviders is a ModelProvider lister over a fixed set (a test seam for the resolver).
type staticProviders struct{ providers []modelprovider.ModelProvider }

func (s staticProviders) List(context.Context) ([]modelprovider.ModelProvider, error) {
	return s.providers, nil
}

// staticSecrets is a SecretResolver over a fixed map (a test seam).
type staticSecrets map[string]string

func (s staticSecrets) Secret(_ context.Context, ref secret.Ref) (string, error) {
	name := ref.Name
	v, ok := s[name]
	if !ok {
		return "", fmt.Errorf("unknown secret %q", name)
	}
	return v, nil
}

// providerServer stands in for a real provider: it checks the Authorization header, records the body it received, and
// answers with a streamed SSE completion.
type providerServer struct {
	server      *httptest.Server
	gotAuth     string
	gotBody     string
	status      int
	errorBody   string
	contentType string
	sseBody     string
}

func newProviderServer() *providerServer {
	ps := &providerServer{
		status:      http.StatusOK,
		contentType: "text/event-stream",
		sseBody:     `data: {"choices":[{"delta":{"content":"hi"}}]}` + "\n\n" + `data: [DONE]` + "\n\n",
	}
	ps.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ps.gotAuth = r.Header.Get("Authorization")
		body, _ := io.ReadAll(r.Body)
		ps.gotBody = string(body)
		if ps.contentType != "" {
			w.Header().Set("Content-Type", ps.contentType)
		}
		w.WriteHeader(ps.status)
		if ps.status >= 200 && ps.status < 300 {
			_, _ = w.Write([]byte(ps.sseBody))
			return
		}
		_, _ = w.Write([]byte(ps.errorBody))
	}))
	return ps
}

func (ps *providerServer) close() { ps.server.Close() }

// AC-C5-1: the model proxy forwards the resolved request to the real provider over HTTP: it POSTs the rewritten
// OpenAI-shaped body to `<baseUrl>/chat/completions`, authenticates with the provider key resolved from the request's
// secretRef (never stored or logged), and streams the provider's response back unchanged (ADR-0116 §2, ADR-0080 §4,
// rules 16/17).
func TestAC_C5_1_ProxyForwardsToTheRealProviderAndStreamsBack(t *testing.T) {
	ps := newProviderServer()
	defer ps.close()

	const providerKey = "sk-super-secret-provider-key"
	providers := staticProviders{providers: []modelprovider.ModelProvider{{
		Name:      "openrouter",
		BaseURL:   ps.server.URL,
		SecretRef: secret.Ref{Namespace: "default", Name: "openrouter-api-key", Key: "api-key"},
		Models:    map[string]string{"fast": "google/gemini-3.8-flash"},
		Default:   true,
	}}}
	resolver := &ProviderResolver{Providers: providers, Secrets: staticSecrets{"openrouter-api-key": providerKey}}
	recorder := transcript.NewMemory()
	p := &ModelProxy{
		Tokens:   tokens.NewIssuer(),
		Upstream: &HTTPUpstream{Secrets: staticSecrets{"openrouter-api-key": providerKey}},
		Recorder: recorder,
		Resolver: resolver,
	}
	token, err := p.Tokens.Issue("run-1", tokens.Grant{})
	if err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions",
		strings.NewReader(`{"model":"tier:fast","messages":[{"role":"user","content":"hi"}]}`))
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	p.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200 (%s)", w.Code, w.Body.String())
	}
	// The provider's token reached the provider (and only there).
	if ps.gotAuth != "Bearer "+providerKey {
		t.Fatalf("provider Authorization = %q, want the resolved key", ps.gotAuth)
	}
	// The provider received the resolved concrete model, not the requested tier.
	if !strings.Contains(ps.gotBody, `"model":"google/gemini-3.8-flash"`) || strings.Contains(ps.gotBody, "tier:fast") {
		t.Fatalf("provider body did not carry the resolved model: %s", ps.gotBody)
	}
	// The provider's streamed SSE came back verbatim with its content type.
	if ct := w.Header().Get("content-type"); ct != "text/event-stream" {
		t.Fatalf("content-type = %q, want text/event-stream", ct)
	}
	if !strings.Contains(w.Body.String(), `"content":"hi"`) || !strings.Contains(w.Body.String(), "data: [DONE]") {
		t.Fatalf("body is not the provider's SSE: %q", w.Body.String())
	}
	// The key never leaks into the factory's observed record (rule 16).
	for _, e := range recorder.Snapshot("run-1") {
		if strings.Contains(e.Content, providerKey) {
			t.Fatalf("the provider key leaked into the observed transcript: %s", e.Content)
		}
	}
}

// AC-C5-1 (continued): a provider error surfaces clearly — the proxy answers 502 and the error names the status and
// the provider's own message, without the key.
func TestAC_C5_1_ProviderErrorSurfacesWithoutTheKey(t *testing.T) {
	ps := newProviderServer()
	defer ps.close()
	ps.status = http.StatusUnauthorized
	ps.errorBody = `{"error":{"message":"invalid api key"}}`

	const providerKey = "sk-do-not-leak"
	resolver := &ProviderResolver{
		Providers: staticProviders{providers: []modelprovider.ModelProvider{{
			Name: "openrouter", BaseURL: ps.server.URL, SecretRef: secret.Ref{Namespace: "default", Name: "openrouter-api-key", Key: "api-key"},
			Models: map[string]string{"fast": "m"}, Default: true,
		}}},
		Secrets: staticSecrets{"openrouter-api-key": providerKey},
	}
	p := &ModelProxy{
		Tokens:   tokens.NewIssuer(),
		Upstream: &HTTPUpstream{Secrets: staticSecrets{"openrouter-api-key": providerKey}},
		Resolver: resolver,
	}
	token, err := p.Tokens.Issue("run-1", tokens.Grant{})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"tier:fast"}`))
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	p.ServeHTTP(w, req)

	if w.Code != http.StatusBadGateway {
		t.Fatalf("code = %d, want 502", w.Code)
	}
	body := w.Body.String()
	if !strings.Contains(body, "401") || !strings.Contains(body, "invalid api key") {
		t.Fatalf("the provider error did not surface: %q", body)
	}
	if strings.Contains(body, providerKey) {
		t.Fatalf("the provider key leaked into the error: %q", body)
	}
}

// The upstream refuses a request with no resolved provider, and one whose secret cannot be resolved.
func TestHTTPUpstreamRefusesUnresolvableRequests(t *testing.T) {
	if _, err := (&HTTPUpstream{}).Complete(context.Background(), UpstreamRequest{Body: []byte("{}")}); err == nil {
		t.Fatal("expected an error when no base URL was resolved")
	}
	u := &HTTPUpstream{}
	if _, err := u.Complete(context.Background(), UpstreamRequest{Body: []byte("{}"), BaseURL: "https://x.example.com/v1", SecretRef: secret.Ref{Name: "missing", Key: "api-key"}}); err == nil {
		t.Fatal("expected an error when a secretRef is named but no secret resolver is configured")
	}
}
