// Acceptance tests for typed artifacts: the `publish_artifact` tool — reached over the scoped HTTP tool surface with a
// run-scoped token, exactly as the data plane does — authorizes the type against the run's declared outputs, validates
// the content against its ArtifactType's JSON Schema, and records the Artifact (ADR-0113).
// Registry: acceptance/criteria.yaml (ADR-0100).
package acceptance

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/artifacttype"
	"github.com/ron96g/beltwise/controlplane/internal/mcp"
	"github.com/ron96g/beltwise/controlplane/internal/tokens"
	"github.com/ron96g/beltwise/controlplane/internal/tools"
	"github.com/ron96g/beltwise/controlplane/internal/transcript"
)

// artifactTypeResource loads one ArtifactType definition from the repository's artifacts/ as a CR, so the tests create
// the real definitions (ADR-0113 §2, AGENTS.md rule 22). Definitions live across several files, so it searches them all.
func artifactTypeResource(t *testing.T, name string) *factoryv1.ArtifactType {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(definitionsRoot, "artifacts", "*.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		f, err := os.Open(file)
		if err != nil {
			t.Fatal(err)
		}
		dec := utilyaml.NewYAMLOrJSONDecoder(f, 4096)
		for {
			var at factoryv1.ArtifactType
			if err := dec.Decode(&at); err != nil {
				if errors.Is(err, io.EOF) {
					break
				}
				_ = f.Close()
				t.Fatal(err)
			}
			if at.Kind == "ArtifactType" && at.Name == name {
				_ = f.Close()
				at.Namespace = "default"
				return &at
			}
		}
		_ = f.Close()
	}
	t.Fatalf("artifact type %q not found in artifacts/", name)
	return nil
}

// artifactResolver resolves ArtifactType CRs from the test client (the Kubernetes-backed resolver).
func artifactResolver(c client.Client) *artifacttype.K8sResolver {
	return &artifacttype.K8sResolver{Client: c, Namespace: "default"}
}

// toolSurface builds the scoped tool surface (served as MCP) with `publish_artifact` bound to the test client, as the
// composition root does (ADR-0080 §5, ADR-0119 §1). It returns the MCP server and its token issuer.
func toolSurface(c client.Client) (*mcp.Server, tokens.Issuer) {
	issuer := tokens.NewIssuer()
	surface := tools.NewSurface(transcript.NewMemory())
	surface.Register(tools.PublishArtifactDescriptor(),
		(&tools.ArtifactPublisher{Client: c, Types: artifactResolver(c), Namespace: "default"}).Tool())
	return &mcp.Server{Verifier: issuer, Surface: surface}, issuer
}

// callTool calls a tool over MCP with a run-scoped token (the data-plane path) and returns the tool's result object and
// the HTTP status.
func callTool(t *testing.T, server *mcp.Server, issuer tokens.Issuer, run, name, body string) (map[string]any, int) {
	t.Helper()
	token, err := issuer.Ensure(run, tokens.Grant{})
	if err != nil {
		t.Fatal(err)
	}
	rpc := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":` + strconv.Quote(name) + `,"arguments":` + body + `}}`
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(rpc))
	req.Header.Set("Authorization", "Bearer "+token)
	server.ServeHTTP(rec, req)

	var out struct {
		Result struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
			IsError bool `json:"isError"`
		} `json:"result"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode %s response (%d): %v: %s", name, rec.Code, err, rec.Body.String())
	}
	if len(out.Result.Content) == 0 {
		t.Fatalf("%s response (%d) has no content: %s", name, rec.Code, rec.Body.String())
	}
	var result map[string]any
	if err := json.Unmarshal([]byte(out.Result.Content[0].Text), &result); err != nil {
		t.Fatalf("%s result is not a JSON object (%d): %v: %s", name, rec.Code, err, out.Result.Content[0].Text)
	}
	return result, rec.Code
}

// planItem is a minimal item an artifact can be owned by.
func planItem(name string) *factoryv1.WorkItem {
	return &factoryv1.WorkItem{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"},
		Spec:       factoryv1.WorkItemSpec{Title: name, SourceRef: factoryv1.LocalRef{Name: "manual"}},
	}
}

// planRun is a run at a stage that declares the implementation-plan output.
func planRun(name, stage string) *factoryv1.AgentRun {
	return &factoryv1.AgentRun{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"},
		Spec: factoryv1.AgentRunSpec{
			WorkItemRef: factoryv1.LocalRef{Name: "item-1"},
			AgentRef:    factoryv1.LocalRef{Name: "planner"},
			Stage:       stage, Step: stage, Outputs: []string{"implementation-plan"},
			MaxSteps: 40, TTLSeconds: 900,
		},
	}
}

func listArtifacts(t *testing.T, c client.Client) []factoryv1.Artifact {
	t.Helper()
	var list factoryv1.ArtifactList
	if err := c.List(context.Background(), &list, client.InNamespace("default")); err != nil {
		t.Fatal(err)
	}
	return list.Items
}

// A conforming implementation-plan: the shape the implementation-plan JSON Schema requires. Its one decision is optional,
// so a flow that reaches the plan stage is not suspended for decisions (that flow is AC-M28-1).
const conformingPlan = `{"risks":"Low","decisions":[{"id":"scope","question":"How big?","options":["minimal","full"],` +
	`"recommendation":"minimal","rationale":"Smallest change.","required":false}]}`

// publishPlan is the publish_artifact call for the conforming plan.
func publishPlan(artifactType, content string) string {
	return `{"artifactType":` + strconv.Quote(artifactType) + `,"content":` + strconv.Quote(content) + `}`
}

// AC-M14-2: the tool surface exposes publish_artifact; over HTTP with a run-scoped token it validates the content
// against the ArtifactType's JSON Schema and, on success, records the Artifact owned by the item, referencing the type.
func TestAC_M14_2_PublishArtifactRecordsConformingContent(t *testing.T) {
	scheme := testScheme(t)
	c := testClient(t, scheme, artifactTypeResource(t, "implementation-plan"), planItem("item-1"), planRun("run-1", "plan"))
	surface, issuer := toolSurface(c)

	got, code := callTool(t, surface, issuer, "run-1", "publish_artifact", publishPlan("implementation-plan", conformingPlan))
	if code != http.StatusOK || got["accepted"] != true {
		t.Fatalf("publish_artifact (%d) = %+v, want accepted", code, got)
	}
	arts := listArtifacts(t, c)
	if len(arts) != 1 {
		t.Fatalf("artifacts = %d, want 1", len(arts))
	}
	a := arts[0]
	if a.Name != got["name"] {
		t.Fatalf("artifact name = %q, want %v", a.Name, got["name"])
	}
	if a.Spec.ArtifactTypeRef.Name != "implementation-plan" {
		t.Fatalf("artifact type = %q, want implementation-plan", a.Spec.ArtifactTypeRef.Name)
	}
	if a.Spec.Stage != "plan" || a.Spec.ProducedBy == nil || a.Spec.ProducedBy.Name != "run-1" {
		t.Fatalf("artifact stage/producedBy = %q/%+v", a.Spec.Stage, a.Spec.ProducedBy)
	}
	if a.Spec.Content != conformingPlan {
		t.Fatalf("artifact content = %q, want the published body", a.Spec.Content)
	}
	if len(a.OwnerReferences) != 1 || a.OwnerReferences[0].Kind != "WorkItem" || a.OwnerReferences[0].Name != "item-1" {
		t.Fatalf("artifact owners = %+v, want the item", a.OwnerReferences)
	}
}

// AC-M14-2: a violation returns a structured error (the failing paths/messages) so the agent repairs and calls again,
// and nothing is recorded.
func TestAC_M14_2_PublishArtifactViolationIsStructured(t *testing.T) {
	scheme := testScheme(t)
	c := testClient(t, scheme, artifactTypeResource(t, "implementation-plan"), planItem("item-1"), planRun("run-1", "plan"))
	surface, issuer := toolSurface(c)

	got, code := callTool(t, surface, issuer, "run-1", "publish_artifact", publishPlan("implementation-plan", `{"risks":"Low"}`))
	if code != http.StatusOK || got["accepted"] != false {
		t.Fatalf("publish_artifact (%d) = %+v, want not accepted", code, got)
	}
	violations, ok := got["violations"].([]any)
	if !ok || len(violations) == 0 {
		t.Fatalf("violations = %#v, want the schema violations", got["violations"])
	}
	first, _ := violations[0].(map[string]any)
	if first["message"] == nil || first["message"] == "" {
		t.Fatalf("violation = %+v, want a message", violations[0])
	}
	if arts := listArtifacts(t, c); len(arts) != 0 {
		t.Fatalf("artifacts = %d, want 0 (nothing recorded)", len(arts))
	}
}

// AC-M14-6: publish_artifact refuses an artifact type the run did not declare as an output, naming the declared outputs,
// and creates nothing.
func TestAC_M14_6_PublishArtifactRefusesUndeclaredType(t *testing.T) {
	scheme := testScheme(t)
	c := testClient(t, scheme, artifactTypeResource(t, "implementation-plan"), artifactTypeResource(t, "spec"),
		planItem("item-1"), planRun("run-1", "plan"))
	surface, issuer := toolSurface(c)

	got, code := callTool(t, surface, issuer, "run-1", "publish_artifact", publishPlan("spec", "# Spec"))
	if code != http.StatusOK || got["accepted"] != false {
		t.Fatalf("publish_artifact (%d) = %+v, want a refusal", code, got)
	}
	if got["reason"] == nil {
		t.Fatalf("refusal = %+v, want a reason naming the declared outputs", got)
	}
	outputs, ok := got["outputs"].([]any)
	if !ok || len(outputs) != 1 || outputs[0] != "implementation-plan" {
		t.Fatalf("refusal outputs = %#v, want the run's declared outputs", got["outputs"])
	}
	if arts := listArtifacts(t, c); len(arts) != 0 {
		t.Fatalf("artifacts = %d, want 0 (nothing recorded)", len(arts))
	}
}

// AC-M14-6: a duplicate publication is reported (the existing artifact's name) and nothing new is created.
func TestAC_M14_6_PublishArtifactReportsDuplicate(t *testing.T) {
	scheme := testScheme(t)
	c := testClient(t, scheme, artifactTypeResource(t, "implementation-plan"), planItem("item-1"), planRun("run-1", "plan"))
	surface, issuer := toolSurface(c)

	first, _ := callTool(t, surface, issuer, "run-1", "publish_artifact", publishPlan("implementation-plan", conformingPlan))
	if first["accepted"] != true {
		t.Fatalf("first publish = %+v, want accepted", first)
	}
	second, _ := callTool(t, surface, issuer, "run-1", "publish_artifact", publishPlan("implementation-plan", conformingPlan))
	if second["accepted"] != false || second["duplicate"] != true {
		t.Fatalf("second publish = %+v, want a duplicate report", second)
	}
	if second["name"] != first["name"] {
		t.Fatalf("duplicate name = %v, want the existing %v", second["name"], first["name"])
	}
	if arts := listArtifacts(t, c); len(arts) != 1 {
		t.Fatalf("artifacts = %d, want 1 (nothing new)", len(arts))
	}
}

// The artifact model: a newer artifact of the same (stage, type) supersedes an older one (via the superseded label),
// never by mutating the older artifact. Published through the surface, like the others.
func TestArtifactSupersessionAcrossRuns(t *testing.T) {
	scheme := testScheme(t)
	c := testClient(t, scheme, artifactTypeResource(t, "implementation-plan"),
		planItem("item-1"), planRun("run-1", "plan"), planRun("run-2", "plan"))
	surface, issuer := toolSurface(c)

	callTool(t, surface, issuer, "run-1", "publish_artifact", publishPlan("implementation-plan", conformingPlan))
	callTool(t, surface, issuer, "run-2", "publish_artifact", publishPlan("implementation-plan", conformingPlan))

	arts := listArtifacts(t, c)
	if len(arts) != 2 {
		t.Fatalf("artifacts = %d, want 2", len(arts))
	}
	var superseded, current int
	for _, a := range arts {
		if a.Labels[factoryv1.ArtifactSupersededLabel] == "true" {
			superseded++
		} else {
			current++
		}
	}
	if superseded != 1 || current != 1 {
		t.Fatalf("superseded/current = %d/%d, want 1/1", superseded, current)
	}
}
