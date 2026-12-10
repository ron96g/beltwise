// Acceptance tests for M34 — diagrams are required in designs (ADR-0146). Registry: acceptance/criteria.yaml.
package acceptance

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/ron96g/beltwise/controlplane/internal/contentcheck"
)

const domainModelWithDiagrams = "# Domain model\n\n```mermaid\nclassDiagram\n  class Cache {\n    +namespaces\n  }\n  Manager --> Cache\n```\n\n" +
	"```mermaid\nsequenceDiagram\n  Manager->>Cache: watch(namespace)\n```\n"

// AC-M34-1: publish_artifact refuses a domain-model without the required diagrams with a structured repair error that
// names each missing one, and records nothing.
func TestAC_M34_1_DomainModelWithoutDiagramsIsRefused(t *testing.T) {
	run := planRun("run-1", "design")
	run.Spec.Outputs = []string{"domain-model"}
	c := testClient(t, testScheme(t), artifactTypeResource(t, "domain-model"), planItem("item-1"), run)
	surface, issuer := toolSurface(c)
	got, code := callTool(t, surface, issuer, "run-1", "publish_artifact", publishPlan("domain-model", "# Domain model\n\nAggregates: Cache."))
	if code != http.StatusOK || got["accepted"] != false {
		t.Fatalf("publish = %d %+v, want refused", code, got)
	}
	text := strings.ToLower(toJSON(got["violations"]))
	if !strings.Contains(text, "the domain model") || !strings.Contains(text, "the flow of the change") || got["repair"] == nil {
		t.Fatalf("violations = %s", text)
	}
	if n := len(listArtifacts(t, c)); n != 0 {
		t.Fatalf("recorded %d artifacts", n)
	}
}

// AC-M34-2: a domain-model with a valid class diagram and a valid sequence diagram is accepted and recorded.
func TestAC_M34_2_DomainModelWithDiagramsIsAccepted(t *testing.T) {
	run := planRun("run-1", "design")
	run.Spec.Outputs = []string{"domain-model"}
	c := testClient(t, testScheme(t), artifactTypeResource(t, "domain-model"), planItem("item-1"), run)
	surface, issuer := toolSurface(c)
	got, _ := callTool(t, surface, issuer, "run-1", "publish_artifact", publishPlan("domain-model", domainModelWithDiagrams))
	if got["accepted"] != true || len(listArtifacts(t, c)) != 1 {
		t.Fatalf("publish = %+v", got)
	}
}

// AC-M34-3: an invalid Mermaid diagram (an unknown type, unbalanced brackets) is refused even when the count is met.
func TestAC_M34_3_InvalidMermaidIsRefused(t *testing.T) {
	run := planRun("run-1", "design")
	run.Spec.Outputs = []string{"domain-model"}
	c := testClient(t, testScheme(t), artifactTypeResource(t, "domain-model"), planItem("item-1"), run)
	surface, issuer := toolSurface(c)
	bad := strings.Replace(domainModelWithDiagrams, "  }\n  Manager", "\n  Manager", 1)
	got, _ := callTool(t, surface, issuer, "run-1", "publish_artifact", publishPlan("domain-model", bad))
	if got["accepted"] != false || !strings.Contains(toJSON(got["violations"]), "unbalanced brackets") {
		t.Fatalf("publish = %+v", got)
	}
}

// AC-M34-4: the domain-model's contract is delivered to the run as requirements (the agent is told before it publishes).
func TestAC_M34_4_RequirementsAreDelivered(t *testing.T) {
	at := artifactTypeResource(t, "domain-model")
	r := contentcheck.Requirements(at.Spec.Markdown)
	if len(r) != 2 || !strings.Contains(r[0], "classDiagram") || !strings.Contains(r[1], "sequenceDiagram") {
		t.Fatalf("requirements = %v", r)
	}
}

func toJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
