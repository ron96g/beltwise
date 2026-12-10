// Acceptance test for delivering the required artifact outputs to the run job (ADR-0113 §5).
// Registry: acceptance/criteria.yaml (ADR-0100).
package acceptance

import (
	"encoding/json"
	"testing"

	runtimepkg "github.com/ron96g/beltwise/controlplane/internal/runtime"
)

// AC-M14-5: a workflow stage declares its artifact outputs, and the run job carries the required artifact types and
// their JSON Schemas to the data plane so the agent is told what to produce (the control plane still validates it).
func TestAC_M14_5_RunJobCarriesOutputsAndSchemas(t *testing.T) {
	scheme := testScheme(t)
	// The demo workflow's plan stage declares `outputs: [implementation-plan]`.
	workflow := workflowFromFile(t, "factory-plan-demo.yaml")
	c := testClient(t, scheme,
		artifactTypeResource(t, "implementation-plan"), workflow, itemOf("item-1", "factory-plan-demo"))

	dp := runtimepkg.NewFake()
	dp.Done = true
	dp.Result = runtimepkg.RunResult{
		Status:    runtimepkg.RunSucceeded,
		Artifacts: []runtimepkg.Artifact{{Type: "implementation-plan", Format: "json", Content: conformingPlan}},
	}
	wi, ar := reconcilers(scheme, c, dp)
	ar.ArtifactTypes = artifactResolver(c)

	// Drive until the plan run has run and the item reaches the plan gate (so the run job was built and started).
	drive(t, wi, ar, c, "item-1", atStage("plan-approval"))

	spec, ok := dp.Spec("default", "item-1", "item-1-plan-r1")
	if !ok {
		t.Fatal("the planner run was not started")
	}
	if len(spec.Outputs) != 1 {
		t.Fatalf("run outputs = %+v, want the stage's one declared output", spec.Outputs)
	}
	out := spec.Outputs[0]
	if out.Type != "implementation-plan" || out.Format != "json" {
		t.Fatalf("output = %+v, want implementation-plan/json", out)
	}
	if len(out.Schema) == 0 {
		t.Fatal("the run job carries no JSON Schema for the output, so the agent is not told the shape")
	}
	var schema map[string]any
	if err := json.Unmarshal(out.Schema, &schema); err != nil {
		t.Fatalf("output schema is not valid JSON: %v", err)
	}
	if schema["type"] != "object" {
		t.Fatalf("output schema = %v, want a JSON Schema object", schema)
	}
}
