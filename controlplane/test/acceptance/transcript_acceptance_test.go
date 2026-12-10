// Acceptance test for the observed/reported transcript split.
// Registry: acceptance/criteria.yaml (ADR-0100).
package acceptance

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ron96g/beltwise/controlplane/internal/controller"
	"github.com/ron96g/beltwise/controlplane/internal/mcp"
	"github.com/ron96g/beltwise/controlplane/internal/proxy"
	runtimepkg "github.com/ron96g/beltwise/controlplane/internal/runtime"
	"github.com/ron96g/beltwise/controlplane/internal/tokens"
	"github.com/ron96g/beltwise/controlplane/internal/tools"
	"github.com/ron96g/beltwise/controlplane/internal/transcript"
)

// observedSurface builds a tool surface with one authoritative-style tool, so the test can prove a tool call is recorded
// as observed without depending on a real factory tool's client (the factory's MCP server offers `publish_artifact`,
// added by the composition root; `finish` is the data plane's local contract, not an MCP tool — ADR-0119 §3).
func observedSurface(recorder transcript.Recorder) *tools.Surface {
	surface := tools.NewSurface(recorder)
	surface.Register(
		mcp.Tool{Name: "echo", InputSchema: json.RawMessage(`{"type":"object"}`)},
		func(_ context.Context, _ string, args json.RawMessage) (any, error) {
			return map[string]any{"got": string(args)}, nil
		},
	)
	return surface
}

func post(t *testing.T, url, token, body string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST %s = %d, want 200", url, resp.StatusCode)
	}
}

// AC-M1-4: transcript events are recorded with the factory's observed record (model and tool calls) kept separate
// from the runtime-reported events.
func TestAC_M1_4_ObservedAndReportedAreSeparate(t *testing.T) {
	issuer := tokens.NewIssuer()
	recorder := transcript.NewMemory()

	// The control-plane services the data plane calls, on their own listener.
	services := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v1/chat/completions":
			(&proxy.ModelProxy{Tokens: issuer, Upstream: &proxy.FakeUpstream{}, Recorder: recorder}).ServeHTTP(w, r)
		case r.URL.Path == "/mcp":
			(&mcp.Server{Verifier: issuer, Surface: observedSurface(recorder)}).ServeHTTP(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	defer services.Close()

	// The run reaches the model proxy and the tool surface (MCP) with its run-scoped token: two observed interactions.
	token, err := issuer.Issue("run-1", tokens.Grant{})
	if err != nil {
		t.Fatal(err)
	}
	post(t, services.URL+"/v1/chat/completions", token, `{"model":"m","messages":[{"role":"user","content":"hi"}]}`)
	post(t, services.URL+"/mcp", token, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"echo","arguments":{"summary":"done"}}}`)

	// The runtime also reports an event; the reconciler records it as reported.
	run := agentRun("run-1")
	scheme := testScheme(t)
	c := testClient(t, scheme, run)
	dataPlane := runtimepkg.NewFake()
	dataPlane.Events = []runtimepkg.Event{{Seq: 1, Role: "assistant", Content: "working"}}
	r := &controller.AgentRunReconciler{Client: c, Scheme: scheme, Provider: dataPlane, Recorder: recorder, Tokens: issuer}
	reconcile(t, r, "run-1") // start
	reconcile(t, r, "run-1") // poll + record reported

	observed, reported := 0, 0
	for _, e := range recorder.Snapshot("run-1") {
		switch e.Source {
		case transcript.Observed:
			observed++
		case transcript.Reported:
			reported++
		}
	}
	// model call, tool request and the tool's answer (tool-result:<name>, ADR-0176 §4).
	if observed != 3 {
		t.Fatalf("observed entries = %d, want 3: %+v", observed, recorder.Snapshot("run-1"))
	}
	if reported != 1 {
		t.Fatalf("reported entries = %d, want 1: %+v", reported, recorder.Snapshot("run-1"))
	}
}
