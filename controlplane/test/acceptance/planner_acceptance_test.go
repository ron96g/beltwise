// Acceptance test for the planner stage: a planner run produces a schema-valid implementation-plan artifact and the
// item pauses at the plan approval gate (ADR-0113 §5). It runs the real workflow definition, not a hand-built one.
// Registry: acceptance/criteria.yaml (ADR-0100).
package acceptance

import (
	"os"
	"path/filepath"
	"testing"

	"sigs.k8s.io/yaml"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	runtimepkg "github.com/ron96g/beltwise/controlplane/internal/runtime"
)

// definitionsRoot is the pinned snapshot of the definitions the tests run against (testdata/definitions/README.md); the
// authored definitions live in the manifests repository, which this repository never reads (ADR-0195).
const definitionsRoot = "testdata/definitions"

// workflowFromFile loads a Workflow definition from the definition fixtures, so the test runs a real workflow
// (ADR-0113 §5).
func workflowFromFile(t *testing.T, file string) *factoryv1.Workflow {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(definitionsRoot, "workflows", file))
	if err != nil {
		t.Fatal(err)
	}
	var wf factoryv1.Workflow
	if err := yaml.Unmarshal(data, &wf); err != nil {
		t.Fatal(err)
	}
	wf.Namespace = "default"
	return &wf
}

// AC-M14-4: a planner stage's run produces a schema-valid implementation-plan artifact and the item pauses at the plan
// approval gate; the phase view shows the plan as that phase's artifact (the browser half is in
// ui/test/e2e/artifacts.spec.ts).
func TestAC_M14_4_PlannerStageProducesPlanAndPausesAtTheGate(t *testing.T) {
	scheme := testScheme(t)
	workflow := workflowFromFile(t, "factory-plan-demo.yaml")
	c := testClient(t, scheme, artifactTypeResource(t, "implementation-plan"), workflow, itemOf("item-1", "factory-plan-demo"))

	// The planner's run reports a schema-valid implementation-plan (the shape the type's JSON Schema requires).
	dp := runtimepkg.NewFake()
	dp.Done = true
	dp.Result = runtimepkg.RunResult{
		Status:    runtimepkg.RunSucceeded,
		Artifacts: []runtimepkg.Artifact{{Type: "implementation-plan", Format: "json", Content: conformingPlan}},
	}
	wi, ar := reconcilers(scheme, c, dp)
	ar.ArtifactTypes = artifactResolver(c)

	got := drive(t, wi, ar, c, "item-1", reached(factoryv1.WorkItemPhase("AwaitingApproval")))
	if got.Status.Phase != factoryv1.WorkItemPhase("AwaitingApproval") {
		t.Fatalf("phase = %q, want AwaitingApproval", got.Status.Phase)
	}
	if got.Status.Stage != "plan-approval" {
		t.Fatalf("stage = %q, want plan-approval (the plan gate)", got.Status.Stage)
	}
	if approvals := listApprovals(t, c); len(approvals) != 1 {
		t.Fatalf("approvals = %d, want 1 (the plan gate)", len(approvals))
	}

	// The planner stage's run produced the plan artifact, in the plan stage, validated and typed. (The item also has
	// its `signal` entry artifact, ADR-0121 §1 — not the planner's output.)
	arts := listArtifacts(t, c)
	var plan *factoryv1.Artifact
	for i := range arts {
		if arts[i].Spec.ArtifactTypeRef.Name == "implementation-plan" {
			plan = &arts[i]
		}
	}
	if plan == nil {
		t.Fatalf("the planner produced no implementation-plan artifact: %+v", arts)
	}
	if plan.Spec.Stage != "plan" {
		t.Fatalf("artifact stage = %q, want plan", plan.Spec.Stage)
	}
	if plan.Spec.ProducedBy == nil || plan.Spec.ProducedBy.Name != "item-1-plan-r1" {
		t.Fatalf("artifact producedBy = %+v, want the planner run", plan.Spec.ProducedBy)
	}
}
