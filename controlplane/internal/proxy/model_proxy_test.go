package proxy

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ron96g/beltwise/controlplane/internal/tokens"
	"github.com/ron96g/beltwise/controlplane/internal/transcript"
)

func TestModelProxyRequiresATokenAndRecordsObserved(t *testing.T) {
	issuer := tokens.NewIssuer()
	recorder := transcript.NewMemory()
	upstream := &FakeUpstream{}
	p := &ModelProxy{Tokens: issuer, Upstream: upstream, Recorder: recorder}

	// Without a token the proxy refuses and never reaches the provider.
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"m"}`))
	w := httptest.NewRecorder()
	p.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("code = %d, want 401", w.Code)
	}
	if upstream.Calls != 0 {
		t.Fatal("the provider was called without a token")
	}

	// With a run-scoped token it serves and records the observed call.
	token, err := issuer.Issue("run-1", tokens.Grant{})
	if err != nil {
		t.Fatal(err)
	}
	req = httptest.NewRequest(http.MethodPost, "/v1/chat/completions",
		strings.NewReader(`{"model":"m","messages":[{"role":"user","content":"hi"}]}`))
	req.Header.Set("Authorization", "Bearer "+token)
	w = httptest.NewRecorder()
	p.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200", w.Code)
	}
	entries := recorder.Snapshot("run-1")
	if len(entries) != 1 || entries[0].Source != transcript.Observed || entries[0].Role != "model" {
		t.Fatalf("entries = %+v", entries)
	}
}

// AC-M11-1: the proxy streams the upstream response — it forwards the upstream body verbatim with the upstream's
// content type, rather than buffering it or hardcoding application/json (ADR-0110 §1).
func TestAC_M11_1_ModelProxyStreamsTheUpstreamResponse(t *testing.T) {
	issuer := tokens.NewIssuer()
	upstream := &FakeUpstream{}
	p := &ModelProxy{Tokens: issuer, Upstream: upstream}

	token, err := issuer.Issue("run-1", tokens.Grant{})
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/chat/completions", strings.NewReader(`{"model":"m"}`))
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	p.ServeHTTP(w, req)

	if got := w.Header().Get("content-type"); got != "text/event-stream" {
		t.Fatalf("content-type = %q, want text/event-stream", got)
	}
	body := w.Body.String()
	if !strings.Contains(body, "data: ") || !strings.Contains(body, "data: [DONE]") {
		t.Fatalf("body is not an SSE stream: %q", body)
	}
	if !strings.Contains(body, `"content":"Hello from the factory model proxy."`) {
		t.Fatalf("body does not carry the upstream chunk: %q", body)
	}
}
