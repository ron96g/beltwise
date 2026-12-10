// Acceptance tests for C4: the factory's scoped tool surface speaks MCP (ADR-0119). The surface is served over the
// control-plane listener/socket; a run reaches it with its run-scoped token. The authoritative tools keep their
// authorization, token and observed recording; the read-only code tools are gone.
// Registry: acceptance/criteria.yaml (ADR-0100).
package acceptance

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/ron96g/beltwise/controlplane/internal/mcp"
	"github.com/ron96g/beltwise/controlplane/internal/tokens"
	"github.com/ron96g/beltwise/controlplane/internal/tools"
	"github.com/ron96g/beltwise/controlplane/internal/transcript"
)

// mcpSurface builds the factory's tool surface served as MCP, with `publish_artifact` bound to the test client, exactly
// as the composition root does (ADR-0119 §1/§2). It returns the MCP server, its token issuer and its recorder.
func mcpSurface(c client.Client) (*mcp.Server, tokens.Issuer, *transcript.Memory) {
	issuer := tokens.NewIssuer()
	recorder := transcript.NewMemory()
	surface := tools.NewSurface(recorder)
	surface.Register(tools.PublishArtifactDescriptor(),
		(&tools.ArtifactPublisher{Client: c, Types: artifactResolver(c), Namespace: "default"}).Tool())
	return &mcp.Server{Name: "software-factory", Version: "v2", Verifier: issuer, Surface: surface}, issuer, recorder
}

// mcpCall sends one JSON-RPC message to the MCP server and returns the raw result object and the HTTP status.
func mcpCall(t *testing.T, server *mcp.Server, token, method, params string) (map[string]any, int) {
	t.Helper()
	body := `{"jsonrpc":"2.0","id":1,"method":` + strconv.Quote(method)
	if params != "" {
		body += `,"params":` + params
	}
	body += `}`
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	server.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		return nil, rec.Code
	}
	var out struct {
		Result map[string]any `json:"result"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode %s (%d): %v: %s", method, rec.Code, err, rec.Body.String())
	}
	return out.Result, rec.Code
}

// mcpToolCall calls a tool over MCP and returns the tool's structured result object (the value the handler returned).
func mcpToolCall(t *testing.T, server *mcp.Server, token, name, args string) (map[string]any, int) {
	t.Helper()
	result, code := mcpCall(t, server, token, "tools/call", `{"name":`+strconv.Quote(name)+`,"arguments":`+args+`}`)
	if code != http.StatusOK {
		return nil, code
	}
	if sc, ok := result["structuredContent"].(map[string]any); ok {
		return sc, code
	}
	// Fall back to the text content (the MCP content block).
	content, _ := result["content"].([]any)
	if len(content) == 0 {
		t.Fatalf("%s returned no content: %+v", name, result)
	}
	first, _ := content[0].(map[string]any)
	text, _ := first["text"].(string)
	var decoded map[string]any
	if err := json.Unmarshal([]byte(text), &decoded); err != nil {
		t.Fatalf("%s content is not a JSON object: %v: %s", name, err, text)
	}
	return decoded, code
}

// contains reports whether haystack holds needle.
func contains(haystack []string, needle string) bool {
	for _, s := range haystack {
		if s == needle {
			return true
		}
	}
	return false
}

// toolNames returns the names of the tools an MCP server offers.
func toolNames(t *testing.T, server *mcp.Server, token string) []string {
	t.Helper()
	result, code := mcpCall(t, server, token, "tools/list", "")
	if code != http.StatusOK {
		t.Fatalf("tools/list = %d", code)
	}
	list, _ := result["tools"].([]any)
	var names []string
	for _, item := range list {
		if m, ok := item.(map[string]any); ok {
			if n, ok := m["name"].(string); ok {
				names = append(names, n)
			}
		}
	}
	return names
}

// AC-C4-1: the factory's scoped tool surface speaks MCP (the official standard), served over the control-plane
// socket; it exposes only the factory's authoritative tools (`publish_artifact`), presented automatically to every run.
func TestAC_C4_1_ToolSurfaceSpeaksMCP(t *testing.T) {
	scheme := testScheme(t)
	c := testClient(t, scheme, artifactTypeResource(t, "implementation-plan"), planItem("item-1"), planRun("run-1", "plan"))
	server, issuer, _ := mcpSurface(c)
	token, err := issuer.Issue("run-1", tokens.Grant{})
	if err != nil {
		t.Fatal(err)
	}

	// The MCP handshake identifies the factory's server and advertises the tools capability.
	init, code := mcpCall(t, server, token, "initialize", `{}`)
	if code != http.StatusOK {
		t.Fatalf("initialize = %d", code)
	}
	info, _ := init["serverInfo"].(map[string]any)
	if info["name"] != "software-factory" {
		t.Fatalf("serverInfo = %+v", info)
	}

	// The factory's authoritative tool is presented automatically. `finish` is the data plane's local run-end contract,
	// not an MCP tool: exposing it here would accept a call without ending the run (ADR-0119 §3). The read-only code
	// tools are gone too (OpenCode's native file tools replace them, ADR-0119 §3).
	names := toolNames(t, server, token)
	if !contains(names, "publish_artifact") {
		t.Fatalf("tools = %v, want publish_artifact", names)
	}
	for _, gone := range []string{"finish", "read_file", "list_files", "search_code"} {
		if contains(names, gone) {
			t.Fatalf("the tool %q must not be on the MCP surface (ADR-0119 §3): %v", gone, names)
		}
	}
}

// AC-C4-1: publish_artifact over MCP still authorizes the type against the run's declared outputs, validates the content
// against the ArtifactType's JSON Schema, and records the Artifact; a violation is a structured error and records
// nothing.
func TestAC_C4_1_PublishArtifactOverMCP(t *testing.T) {
	scheme := testScheme(t)
	c := testClient(t, scheme, artifactTypeResource(t, "implementation-plan"), artifactTypeResource(t, "spec"),
		planItem("item-1"), planRun("run-1", "plan"))
	server, issuer, _ := mcpSurface(c)
	token, err := issuer.Issue("run-1", tokens.Grant{})
	if err != nil {
		t.Fatal(err)
	}

	// An undeclared type is refused, naming the declared outputs, and records nothing.
	got, code := mcpToolCall(t, server, token, "publish_artifact", publishPlan("spec", "# Spec"))
	if code != http.StatusOK || got["accepted"] != false || got["reason"] == nil {
		t.Fatalf("undeclared type over MCP = %d %+v, want a refusal", code, got)
	}
	if arts := listArtifacts(t, c); len(arts) != 0 {
		t.Fatalf("artifacts = %d, want 0 after a refusal", len(arts))
	}

	// A schema violation is a structured error and records nothing.
	got, code = mcpToolCall(t, server, token, "publish_artifact", publishPlan("implementation-plan", `{"risks":"Low"}`))
	if code != http.StatusOK || got["accepted"] != false {
		t.Fatalf("violation over MCP = %d %+v, want not accepted", code, got)
	}
	if violations, ok := got["violations"].([]any); !ok || len(violations) == 0 {
		t.Fatalf("violations = %#v, want the schema violations", got["violations"])
	}
	if arts := listArtifacts(t, c); len(arts) != 0 {
		t.Fatalf("artifacts = %d, want 0 after a violation", len(arts))
	}

	// A conforming artifact is recorded, owned by the item and referencing the type.
	got, code = mcpToolCall(t, server, token, "publish_artifact", publishPlan("implementation-plan", conformingPlan))
	if code != http.StatusOK || got["accepted"] != true {
		t.Fatalf("conforming publish over MCP = %d %+v, want accepted", code, got)
	}
	arts := listArtifacts(t, c)
	if len(arts) != 1 || arts[0].Spec.ArtifactTypeRef.Name != "implementation-plan" {
		t.Fatalf("artifacts = %+v, want one implementation-plan", arts)
	}
}

// AC-C4-3: the factory's authoritative tools keep their authorization, run-scoped token and observed recording, and the
// read-only code tools are removed in favour of OpenCode's native file tools.
func TestAC_C4_3_AuthoritativeToolsKeepAuthority(t *testing.T) {
	scheme := testScheme(t)
	c := testClient(t, scheme, artifactTypeResource(t, "implementation-plan"), planItem("item-1"), planRun("run-1", "plan"))
	server, issuer, recorder := mcpSurface(c)

	// No token: the surface is unreachable (rule 16).
	if _, code := mcpCall(t, server, "", "tools/list", ""); code != http.StatusUnauthorized {
		t.Fatalf("tools/list without a token = %d, want 401", code)
	}

	// The authoritative tool is only reachable with the run's token, and the call is recorded as observed (rule 14).
	token, err := issuer.Issue("run-1", tokens.Grant{})
	if err != nil {
		t.Fatal(err)
	}
	if _, code := mcpToolCall(t, server, token, "publish_artifact", publishPlan("implementation-plan", conformingPlan)); code != http.StatusOK {
		t.Fatalf("publish_artifact with a token = %d, want 200", code)
	}
	observed := 0
	for _, e := range recorder.Snapshot("run-1") {
		if e.Source == transcript.Observed && e.Role == "tool:publish_artifact" {
			observed++
		}
	}
	if observed != 1 {
		t.Fatalf("observed publish_artifact entries = %d, want 1: %+v", observed, recorder.Snapshot("run-1"))
	}

	// The read-only code tools are not offered (ADR-0119 §3): the agent reads code with OpenCode's native file tools.
	names := toolNames(t, server, token)
	for _, gone := range []string{"read_file", "list_files", "search_code"} {
		if contains(names, gone) {
			t.Fatalf("the read-only code tool %q must be gone: %v", gone, names)
		}
	}
}
