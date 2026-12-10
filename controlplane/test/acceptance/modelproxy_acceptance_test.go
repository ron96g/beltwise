// Acceptance test for the model proxy resolving a tier through a ModelProvider (C2, ADR-0116 §2).
// Registry: acceptance/criteria.yaml (ADR-0100, AGENTS.md rule 17).
package acceptance

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ron96g/beltwise/controlplane/internal/secret"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/modelprovider"
	"github.com/ron96g/beltwise/controlplane/internal/proxy"
	"github.com/ron96g/beltwise/controlplane/internal/tokens"
	"github.com/ron96g/beltwise/controlplane/internal/transcript"
)

// capturingUpstream records the body the proxy forwarded, so the test can assert the concrete model reached it.
type capturingUpstream struct {
	body  []byte
	calls int
}

func (u *capturingUpstream) Complete(_ context.Context, req proxy.UpstreamRequest) (proxy.Stream, error) {
	u.calls++
	u.body = req.Body
	return &captureStream{r: strings.NewReader("data: [DONE]\n\n")}, nil
}

type captureStream struct{ r io.Reader }

func (s *captureStream) ContentType() string        { return "text/event-stream" }
func (s *captureStream) Read(p []byte) (int, error) { return s.r.Read(p) }
func (s *captureStream) Close() error               { return nil }

func provider(name string, def bool, secret string, models, agentModels map[string]string) *factoryv1.ModelProvider {
	return &factoryv1.ModelProvider{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"},
		Spec: factoryv1.ModelProviderSpec{
			Type:        "openai-compatible",
			BaseURL:     "https://" + name + ".example.com/v1",
			SecretRef:   &factoryv1.SecretKeySelector{Name: secret, Key: "api-key"},
			Models:      factoryv1.TierStrings(models),
			AgentModels: agentModels,
			Default:     def,
		},
	}
}

// post sends a model-shaped request with a run-scoped token and returns the recorder.
func postModel(t *testing.T, p *proxy.ModelProxy, token, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	p.ServeHTTP(w, req)
	return w
}

// AC-C2-2: the model proxy resolves a requested tier (or agent) to a concrete model through the ModelProvider
// (agentModels else models[tier]; the default provider, else the first whose secret resolves) and forwards the resolved
// request; --chat-model is removed (rule 17).
func TestAC_C2_2_ModelProxyResolvesTierThroughModelProvider(t *testing.T) {
	openrouter := provider("openrouter", true, "openrouter-api-key",
		map[string]string{"fast": "google/gemini-3.8-flash", "coding": "anthropic/claude-sonnet-5.5"},
		map[string]string{"reviewer": "openai/gpt-6.2-astra-pro"})
	anthropic := provider("anthropic", false, "anthropic-api-key",
		map[string]string{"fast": "claude-haiku-4-5"}, nil)
	// Three non-default providers map the same tier `mini`, so selection is decided by name. `alpha`'s secret does NOT
	// resolve (it is absent from the secret resolver below), so `alpha` is skipped: the first by name whose secret
	// resolves wins (gamma, before zeta) — proving the "first whose secret resolves" branch.
	alpha := provider("alpha", false, "alpha-key", map[string]string{"mini": "alpha-mini", "mini-only": "alpha-only"}, nil)
	gamma := provider("gamma", false, "gamma-key", map[string]string{"mini": "gamma-mini"}, nil)
	zeta := provider("zeta", false, "zeta-key", map[string]string{"mini": "zeta-mini"}, nil)

	c := testClient(t, testScheme(t), openrouter, anthropic, alpha, gamma, zeta)
	resolver := &proxy.ProviderResolver{
		Providers: &modelprovider.K8sResolver{Client: c, Namespace: "default"},
		// `alpha-key` is deliberately absent: a provider whose secret does not resolve must be skipped (rule 16).
		Secrets: secret.Memory{
			"openrouter-api-key/api-key": "k", "anthropic-api-key/api-key": "k", "gamma-key/api-key": "k", "zeta-key/api-key": "k",
		},
	}
	issuer := tokens.NewIssuer()
	recorder := transcript.NewMemory()
	upstream := &capturingUpstream{}
	p := &proxy.ModelProxy{Tokens: issuer, Upstream: upstream, Recorder: recorder, Resolver: resolver}
	token, err := issuer.Issue("run-1", tokens.Grant{})
	if err != nil {
		t.Fatal(err)
	}

	// A `tier:fast` request resolves to the default provider's concrete model, and the upstream receives it.
	if w := postModel(t, p, token, `{"model":"tier:fast","messages":[{"role":"user","content":"hi"}]}`); w.Code != http.StatusOK {
		t.Fatalf("tier:fast code = %d, want 200 (%s)", w.Code, w.Body.String())
	}
	if !strings.Contains(string(upstream.body), `"model":"google/gemini-3.8-flash"`) {
		t.Fatalf("upstream body did not carry the resolved model: %s", upstream.body)
	}
	if strings.Contains(string(upstream.body), "tier:fast") {
		t.Fatalf("upstream body still carried the tier: %s", upstream.body)
	}
	// The observed record names the resolved provider and the requested tier (rule 14).
	entries := recorder.Snapshot("run-1")
	if len(entries) != 1 || entries[0].Source != transcript.Observed || entries[0].Role != "model" {
		t.Fatalf("observed entries = %+v", entries)
	}
	if !strings.Contains(entries[0].Content, `"provider":"openrouter"`) ||
		!strings.Contains(entries[0].Content, `"model":"google/gemini-3.8-flash"`) {
		t.Fatalf("observed record does not name the resolved provider/model: %s", entries[0].Content)
	}

	// A request naming an agent resolves through agentModels (ADR-0028).
	if w := postModel(t, p, token, `{"model":"reviewer","messages":[]}`); w.Code != http.StatusOK {
		t.Fatalf("agent code = %d, want 200", w.Code)
	}
	if !strings.Contains(string(upstream.body), `"model":"openai/gpt-6.2-astra-pro"`) {
		t.Fatalf("agent request did not resolve through agentModels: %s", upstream.body)
	}

	// With no default provider, the first by name whose secret resolves wins. `alpha` is earlier by name but its
	// secret does not resolve, so it is skipped and `gamma` wins over `zeta`.
	if w := postModel(t, p, token, `{"model":"tier:mini","messages":[]}`); w.Code != http.StatusOK {
		t.Fatalf("tier:mini code = %d, want 200", w.Code)
	}
	if !strings.Contains(string(upstream.body), `"model":"gamma-mini"`) {
		t.Fatalf("a provider whose secret does not resolve was not skipped: %s", upstream.body)
	}

	// A provider whose secret does not resolve is unusable: `alpha` alone maps `mini-only`, so the request is refused
	// and the upstream is never called.
	before := upstream.calls
	if w := postModel(t, p, token, `{"model":"tier:mini-only","messages":[]}`); w.Code != http.StatusBadRequest {
		t.Fatalf("tier only an unresolvable provider maps: code = %d, want 400", w.Code)
	}
	if upstream.calls != before {
		t.Fatal("the upstream was called for a tier only an unresolvable provider maps")
	}

	// A tier no provider maps is refused, and the upstream is not called.
	before = upstream.calls
	if w := postModel(t, p, token, `{"model":"tier:nonexistent","messages":[]}`); w.Code != http.StatusBadRequest {
		t.Fatalf("unmapped tier code = %d, want 400", w.Code)
	}
	if upstream.calls != before {
		t.Fatal("the upstream was called for a request no provider maps")
	}
}

// AC-C5-3: the model proxy caps the output tokens the upstream is asked for (ADR-0125, ADR-0080 §4). A client asking
// for the model's maximum is capped to the factory's limit, a smaller request is left as asked, an omitted field is
// set to the cap, and the applied cap is recorded as an observed fact. Whichever field the client sent
// (`max_tokens` or OpenCode's `max_completion_tokens`) is bounded, so the client can never raise the request above it.
func TestAC_C5_3_ModelProxyCapsOutputTokens(t *testing.T) {
	issuer := tokens.NewIssuer()
	recorder := transcript.NewMemory()
	upstream := &capturingUpstream{}
	p := &proxy.ModelProxy{Tokens: issuer, Upstream: upstream, Recorder: recorder, MaxOutputTokens: 8192}
	token, err := issuer.Issue("run-1", tokens.Grant{})
	if err != nil {
		t.Fatal(err)
	}

	// A client asking for the model's maximum (65536) is capped, and the applied cap is recorded as an observed fact.
	if w := postModel(t, p, token, `{"model":"m","messages":[{"role":"user","content":"hi"}],"max_tokens":65536}`); w.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200 (%s)", w.Code, w.Body.String())
	}
	if !strings.Contains(string(upstream.body), `"max_tokens":8192`) {
		t.Fatalf("the forwarded body was not capped: %s", upstream.body)
	}
	entries := recorder.Snapshot("run-1")
	if len(entries) == 0 || !strings.Contains(entries[len(entries)-1].Content, `"max_tokens":8192`) {
		t.Fatalf("the applied cap was not recorded: %+v", entries)
	}

	// A request below the cap is left as asked.
	if w := postModel(t, p, token, `{"model":"m","messages":[],"max_tokens":2048}`); w.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200", w.Code)
	}
	if !strings.Contains(string(upstream.body), `"max_tokens":2048`) || strings.Contains(string(upstream.body), `"max_tokens":8192`) {
		t.Fatalf("a request below the cap was not left as asked: %s", upstream.body)
	}

	// A client that asked for no bound gets the cap, so the upstream always has one.
	if w := postModel(t, p, token, `{"model":"m","messages":[]}`); w.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200", w.Code)
	}
	if !strings.Contains(string(upstream.body), `"max_tokens":8192`) {
		t.Fatalf("an omitted bound was not set to the cap: %s", upstream.body)
	}

	// OpenCode's OpenAI-compatible provider names the field `max_completion_tokens` for a generic base URL; it is
	// bounded too, so the cap holds whichever field the client sent.
	if w := postModel(t, p, token, `{"model":"m","messages":[],"max_completion_tokens":65536}`); w.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200", w.Code)
	}
	if !strings.Contains(string(upstream.body), `"max_completion_tokens":8192`) {
		t.Fatalf("max_completion_tokens was not capped: %s", upstream.body)
	}
	if strings.Contains(string(upstream.body), "65536") {
		t.Fatalf("the client raised the request above the cap: %s", upstream.body)
	}
}
