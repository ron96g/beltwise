// Acceptance tests for C22 — every published Mermaid diagram parses (ADR-0160). Registry: acceptance/criteria.yaml.
package acceptance

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/ron96g/beltwise/controlplane/internal/diagram"
	"github.com/ron96g/beltwise/controlplane/internal/mcp"
	"github.com/ron96g/beltwise/controlplane/internal/tokens"
	"github.com/ron96g/beltwise/controlplane/internal/tools"
	"github.com/ron96g/beltwise/controlplane/internal/transcript"
)

// The diagram an agent published in a pr-explanation: a dotted edge label ends at its first '.', so Mermaid refuses it.
const badFlow = "flowchart LR\n  B[Bundle] -. human sets cp.ei.telekom.de/migration-approved-hash .-> R[Release]"
const quotedFlow = "flowchart LR\n  B[Bundle] -. \"human sets cp.ei.telekom.de/migration-approved-hash\" .-> R[Release]"

func fenced(d string) string { return "```mermaid\n" + d + "\n```\n" }

// sharedHelper is one real mermaid-check helper for the package (a cold start once), or nil when node or the helper's
// node_modules are unavailable.
var sharedHelper = sync.OnceValue(func() *diagram.Node {
	node, err := exec.LookPath("node")
	script, _ := filepath.Abs(filepath.Join("..", "..", "mermaid-check", "check.mjs"))
	if err != nil {
		return nil
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(script), "node_modules", "mermaid")); err != nil {
		return nil
	}
	return &diagram.Node{Node: node, Script: script, Timeout: 60 * time.Second}
})

func realHelper(t *testing.T) *diagram.Node {
	t.Helper()
	h := sharedHelper()
	if h == nil {
		t.Skip("node or controlplane/mermaid-check/node_modules unavailable (run npm ci there)")
	}
	return h
}

// fakeMermaid refuses a diagram containing an unquoted dotted label the way Mermaid does (hermetic).
var fakeMermaid = diagram.Func(func(_ context.Context, ds []string) ([]diagram.Error, error) {
	var out []diagram.Error
	for i, d := range ds {
		if strings.Contains(d, "-. human") {
			out = append(out, diagram.Error{Diagram: i + 1, Line: 2, Message: "Lexical error on line 2. Unrecognized text."})
		}
	}
	return out, nil
})

func explanationPublisher(t *testing.T, v diagram.Validator, typ string) (*mcp.Server, tokens.Issuer, client.Client) {
	t.Helper()
	run := planRun("run-1", "explain")
	run.Spec.Outputs = []string{typ}
	c := testClient(t, testScheme(t), artifactTypeResource(t, typ), planItem("item-1"), run)
	issuer := tokens.NewIssuer()
	surface := tools.NewSurface(transcript.NewMemory())
	surface.Register(tools.PublishArtifactDescriptor(), (&tools.ArtifactPublisher{Client: c, Types: artifactResolver(c), Namespace: "default", Diagrams: v}).Tool())
	return &mcp.Server{Verifier: issuer, Surface: surface}, issuer, c
}

func parseViolations(t *testing.T, got map[string]any) []map[string]any {
	t.Helper()
	var vs []map[string]any
	_ = json.Unmarshal([]byte(toJSON(got["violations"])), &vs)
	return vs
}

// AC-C22-1: a markdown artifact without a content contract (pr-explanation) whose diagram Mermaid refuses is refused
// with Mermaid's message, the diagram and the line, and nothing is recorded.
func TestAC_C22_1_UnparseableDiagramIsRefused(t *testing.T) {
	for name, v := range map[string]func(*testing.T) diagram.Validator{
		"fake":    func(*testing.T) diagram.Validator { return fakeMermaid },
		"mermaid": func(t *testing.T) diagram.Validator { return realHelper(t) },
	} {
		t.Run(name, func(t *testing.T) {
			surface, issuer, c := explanationPublisher(t, v(t), "pr-explanation")
			got, _ := callTool(t, surface, issuer, "run-1", "publish_artifact", publishPlan("pr-explanation", "# Why\n\n"+fenced(badFlow)))
			vs := parseViolations(t, got)
			if got["accepted"] != false || len(vs) != 1 || vs[0]["diagram"] != 1.0 || vs[0]["line"] != 2.0 ||
				!strings.Contains(vs[0]["message"].(string), "Lexical error on line 2") || got["repair"] == nil {
				t.Fatalf("publish = %s", toJSON(got))
			}
			if n := len(listArtifacts(t, c)); n != 0 {
				t.Fatalf("recorded %d artifacts", n)
			}
		})
	}
}

// AC-C22-2: the same diagram with the edge label quoted parses and the artifact is recorded.
func TestAC_C22_2_QuotedDiagramIsRecorded(t *testing.T) {
	surface, issuer, c := explanationPublisher(t, realHelper(t), "pr-explanation")
	got, _ := callTool(t, surface, issuer, "run-1", "publish_artifact", publishPlan("pr-explanation", "# Why\n\n"+fenced(quotedFlow)))
	if got["accepted"] != true || len(listArtifacts(t, c)) != 1 {
		t.Fatalf("publish = %s", toJSON(got))
	}
}

// AC-C22-3: with several diagrams, the violation names the failing one (by number) and only it.
func TestAC_C22_3_TheFailingDiagramIsNamed(t *testing.T) {
	surface, issuer, _ := explanationPublisher(t, realHelper(t), "pr-explanation")
	content := "# Why\n\n" + fenced("sequenceDiagram\n  A->>B: hi") + "\n" + fenced(quotedFlow) + "\n" + fenced(badFlow)
	got, _ := callTool(t, surface, issuer, "run-1", "publish_artifact", publishPlan("pr-explanation", content))
	vs := parseViolations(t, got)
	if got["accepted"] != false || len(vs) != 1 || vs[0]["diagram"] != 3.0 || !strings.Contains(vs[0]["message"].(string), "mermaid diagram #3") {
		t.Fatalf("publish = %s", toJSON(got))
	}
}

// AC-C22-4: a type's content contract still applies: parseable diagrams that miss a required purpose are refused, and
// a domain-model with its required, parseable diagrams is recorded.
func TestAC_C22_4_ContractChecksStillApply(t *testing.T) {
	surface, issuer, c := explanationPublisher(t, realHelper(t), "domain-model")
	got, _ := callTool(t, surface, issuer, "run-1", "publish_artifact", publishPlan("domain-model", "# Domain model\n\n"+fenced(quotedFlow)))
	if got["accepted"] != false || !strings.Contains(toJSON(got["violations"]), "missing a ```mermaid diagram") {
		t.Fatalf("publish = %s", toJSON(got))
	}
	got, _ = callTool(t, surface, issuer, "run-1", "publish_artifact", publishPlan("domain-model", domainModelWithDiagrams))
	if got["accepted"] != true || len(listArtifacts(t, c)) != 1 {
		t.Fatalf("publish = %s", toJSON(got))
	}
}

// AC-C22-5: when the parser is unavailable (no node, a broken helper, a timeout) publish fails closed with an
// infrastructure error that says so — not a repair verdict — and records nothing; content without diagrams is unaffected.
func TestAC_C22_5_UnavailableParserFailsClosed(t *testing.T) {
	for name, v := range map[string]diagram.Validator{
		"no node": &diagram.Node{Script: "check.mjs"},
		"crashed": &diagram.Node{Node: "/bin/false", Script: "x", Timeout: 5 * time.Second},
		"timeout": diagram.Func(func(context.Context, []string) ([]diagram.Error, error) {
			return nil, errors.New("timed out after 30s")
		}),
	} {
		t.Run(name, func(t *testing.T) {
			surface, issuer, c := explanationPublisher(t, v, "pr-explanation")
			text, isErr := rawCall(t, surface, issuer, publishPlan("pr-explanation", "# Why\n\n"+fenced(quotedFlow)))
			if !isErr || !strings.Contains(text, "nothing was recorded") {
				t.Fatalf("result = %v %s, want an infrastructure error", isErr, text)
			}
			if n := len(listArtifacts(t, c)); n != 0 {
				t.Fatalf("recorded %d artifacts", n)
			}
			got, _ := callTool(t, surface, issuer, "run-1", "publish_artifact", publishPlan("pr-explanation", "# Why\n\nNo diagram."))
			if got["accepted"] != true {
				t.Fatalf("publish without diagrams = %s", toJSON(got))
			}
		})
	}
}

// AC-C22-6: the helper's Mermaid is the version the console renders with (ui/package-lock.json) and pinned exactly.
func TestAC_C22_6_MermaidVersionMatchesTheConsole(t *testing.T) {
	var ui struct {
		Packages map[string]struct{ Version string } `json:"packages"`
	}
	var helper struct {
		Dependencies map[string]string `json:"dependencies"`
	}
	readJSON(t, filepath.Join("..", "..", "..", "ui", "package-lock.json"), &ui)
	readJSON(t, filepath.Join("..", "..", "mermaid-check", "package.json"), &helper)
	want := ui.Packages["node_modules/mermaid"].Version
	if want == "" || helper.Dependencies["mermaid"] != want {
		t.Fatalf("helper pins mermaid %q, the console renders with %q", helper.Dependencies["mermaid"], want)
	}
	if h := sharedHelper(); h != nil {
		got, err := h.Version(context.Background())
		if err != nil || got != want {
			t.Fatalf("installed helper mermaid = %q (%v), want %q", got, err, want)
		}
	}
}

func readJSON(t *testing.T, path string, v any) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, v); err != nil {
		t.Fatal(err)
	}
}

// rawCall calls publish_artifact and returns the result text and whether it is an MCP error result.
func rawCall(t *testing.T, server *mcp.Server, issuer tokens.Issuer, body string) (string, bool) {
	t.Helper()
	token, _ := issuer.Ensure("run-1", tokens.Grant{})
	rpc := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"publish_artifact","arguments":` + body + `}}`
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(rpc))
	req.Header.Set("Authorization", "Bearer "+token)
	server.ServeHTTP(rec, req)
	var out struct {
		Result struct {
			Content []struct{ Text string } `json:"content"`
			IsError bool                    `json:"isError"`
		} `json:"result"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || len(out.Result.Content) == 0 {
		t.Fatalf("response %s: %v", rec.Body.String(), err)
	}
	return out.Result.Content[0].Text, out.Result.IsError
}
