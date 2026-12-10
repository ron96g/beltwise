package workflow

import (
	"testing"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/gate"
)

func wf(stages ...factoryv1.StageSpec) *factoryv1.Workflow {
	return &factoryv1.Workflow{Spec: factoryv1.WorkflowSpec{Phases: []factoryv1.WorkflowPhase{{Name: "p", Stages: stages}}}}
}

func TestCompileRejectsMalformedWorkflows(t *testing.T) {
	if _, err := Compile(wf()); err == nil {
		t.Fatal("expected an error for a workflow with no stages")
	}
	if _, err := Compile(wf(factoryv1.StageSpec{Name: "a"}, factoryv1.StageSpec{Name: "a"})); err == nil {
		t.Fatal("expected an error for duplicate stage names")
	}
}

func TestCompileRejectsMalformedStepsAndLoops(t *testing.T) {
	// A step must name its agent.
	noAgent := wf(factoryv1.StageSpec{Name: "build", Steps: []factoryv1.StageStepSpec{{Name: "draft"}}})
	if _, err := Compile(noAgent); err == nil {
		t.Fatal("expected an error for a step with no agentRef")
	}
	// Step names must be unique within the stage.
	dup := wf(factoryv1.StageSpec{Name: "build", Steps: []factoryv1.StageStepSpec{
		{Name: "draft", AgentRef: &factoryv1.LocalRef{Name: "developer"}},
		{Name: "draft", AgentRef: &factoryv1.LocalRef{Name: "developer"}},
	}})
	if _, err := Compile(dup); err == nil {
		t.Fatal("expected an error for duplicate step names")
	}
	// A stage is either single-agent or multi-step, never both.
	both := wf(factoryv1.StageSpec{Name: "build", AgentRef: &factoryv1.LocalRef{Name: "developer"},
		Steps: []factoryv1.StageStepSpec{{Name: "draft", AgentRef: &factoryv1.LocalRef{Name: "developer"}}}})
	if _, err := Compile(both); err == nil {
		t.Fatal("expected an error for a stage declaring both agentRef and steps")
	}
	// A loop must return to a stage that exists.
	badGoto := wf(factoryv1.StageSpec{Name: "review", Loop: &factoryv1.StageLoopSpec{
		When: &factoryv1.LoopWhenSpec{Outcome: "changes-requested"}, Goto: "missing", MaxAttempts: 1,
	}})
	if _, err := Compile(badGoto); err == nil {
		t.Fatal("expected an error for a loop to an unknown stage")
	}
	// A loop must declare its outcome.
	noWhen := wf(factoryv1.StageSpec{Name: "review", Loop: &factoryv1.StageLoopSpec{Goto: "review", MaxAttempts: 1}})
	if _, err := Compile(noWhen); err == nil {
		t.Fatal("expected an error for a loop with no when.outcome")
	}
	// A loop must bound itself with maxAttempts >= 1 (the CRD's minimum is defence in depth; the compiler re-checks).
	noBound := wf(factoryv1.StageSpec{Name: "review", Loop: &factoryv1.StageLoopSpec{
		When: &factoryv1.LoopWhenSpec{Outcome: "changes-requested"}, Goto: "review", MaxAttempts: 0,
	}})
	if _, err := Compile(noBound); err == nil {
		t.Fatal("expected an error for a loop with maxAttempts < 1")
	}
}

func TestCompileStepsAndLoop(t *testing.T) {
	// AC-M17-1: a stage compiles its ordered steps with their own agents, inputs and outputs.
	// AC-M17-3: a stage compiles its loop (when/goto/maxAttempts).
	compiled, err := Compile(wf(
		factoryv1.StageSpec{Name: "implement", AgentRef: &factoryv1.LocalRef{Name: "developer"}},
		factoryv1.StageSpec{Name: "build", Steps: []factoryv1.StageStepSpec{
			{Name: "draft", AgentRef: &factoryv1.LocalRef{Name: "developer"}, Inputs: []string{"spec"}, Outputs: []string{"implementation-plan"}},
			{Name: "polish", AgentRef: &factoryv1.LocalRef{Name: "reviewer"}, Model: &factoryv1.StepModel{Tier: "coding"}, Outcomes: []string{"pass", "changes-requested"}},
		}},
		factoryv1.StageSpec{Name: "review", Loop: &factoryv1.StageLoopSpec{
			When: &factoryv1.LoopWhenSpec{Outcome: "changes-requested"}, Goto: "build", MaxAttempts: 2,
		}},
	))
	if err != nil {
		t.Fatal(err)
	}
	build, ok := compiled.Get("build")
	if !ok || len(build.Steps) != 2 {
		t.Fatalf("build stage = %+v, want two steps", build)
	}
	if build.Steps[0].Name != "draft" || build.Steps[0].AgentRef.Name != "developer" || build.Steps[0].Inputs[0] != "spec" {
		t.Fatalf("step 0 = %+v", build.Steps[0])
	}
	if build.Steps[1].ModelTier != "coding" || len(build.Steps[1].Outcomes) != 2 {
		t.Fatalf("step 1 = %+v", build.Steps[1])
	}
	review, _ := compiled.Get("review")
	if review.Loop == nil || review.Loop.Goto != "build" || review.Loop.MaxAttempts != 2 {
		t.Fatalf("review loop = %+v", review.Loop)
	}
}

// AC-M17-5: a Unit stage resolves its agent the way a step does — its own agentRef, or the agent of its single step
// (the step that implements each Unit) — so the compiled stage carries the agent every Unit run needs; a Unit stage
// whose agent cannot be resolved is rejected at compile time, never left to fail at run time.
func TestCompileResolvesUnitStageAgent(t *testing.T) {
	// The agent is declared on the stage's single step: the compiled stage adopts it (and the step's inputs/outputs).
	stepStage := wf(factoryv1.StageSpec{Name: "implement", Steps: []factoryv1.StageStepSpec{{
		Name:     "write-code",
		AgentRef: &factoryv1.LocalRef{Name: "developer"},
		Inputs:   []string{"spec"},
		Outputs:  []string{"unit-result"},
	}}})
	stepStage.Spec.UnitExecution = &factoryv1.UnitExecutionSpec{Stage: "implement"}
	compiled, err := Compile(stepStage)
	if err != nil {
		t.Fatalf("a unit stage with one step did not compile: %v", err)
	}
	implement, _ := compiled.Get("implement")
	if implement.AgentRef == nil || implement.AgentRef.Name != "developer" {
		t.Fatalf("unit stage agent = %+v, want the step's developer", implement.AgentRef)
	}
	if len(implement.Inputs) != 1 || implement.Inputs[0] != "spec" {
		t.Fatalf("unit stage inputs = %v, want the step's [spec]", implement.Inputs)
	}
	if len(implement.Outputs) != 1 || implement.Outputs[0] != "unit-result" {
		t.Fatalf("unit stage outputs = %v, want the step's [unit-result]", implement.Outputs)
	}

	// A Unit stage with no agent at all is rejected at compile time.
	noAgent := wf(factoryv1.StageSpec{Name: "implement"})
	noAgent.Spec.UnitExecution = &factoryv1.UnitExecutionSpec{Stage: "implement"}
	if _, err := Compile(noAgent); err == nil {
		t.Fatal("expected an error for a unit stage with no agentRef and no steps")
	}

	// A Unit stage with several steps is ambiguous (one agent implements its Units) and rejected.
	manySteps := wf(factoryv1.StageSpec{Name: "implement", Steps: []factoryv1.StageStepSpec{
		{Name: "a", AgentRef: &factoryv1.LocalRef{Name: "developer"}},
		{Name: "b", AgentRef: &factoryv1.LocalRef{Name: "reviewer"}},
	}})
	manySteps.Spec.UnitExecution = &factoryv1.UnitExecutionSpec{Stage: "implement"}
	if _, err := Compile(manySteps); err == nil {
		t.Fatal("expected an error for a unit stage with several steps")
	}
}

func TestRouteResolvesOutcomes(t *testing.T) {
	compiled, err := Compile(wf(
		factoryv1.StageSpec{Name: "implement", Gate: &factoryv1.GateSpec{Type: "decision", Routes: map[string]factoryv1.GateRoute{
			"pass": {Next: "review"},
			"fail": {Next: "fix"},
		}}},
		factoryv1.StageSpec{Name: "review"},
		factoryv1.StageSpec{Name: "fix"},
	))
	if err != nil {
		t.Fatal(err)
	}
	if next, end := compiled.Route("implement", "fail"); next != "fix" || end {
		t.Fatalf("fail -> %q, end=%v; want fix", next, end)
	}
	if next, end := compiled.Route("implement", "pass"); next != "review" || end {
		t.Fatalf("pass -> %q, end=%v; want review", next, end)
	}
	if _, end := compiled.Route("implement", "unknown"); !end {
		t.Fatal("an unknown outcome on a decision gate should end the item")
	}
	// A stage with no gate advances to the next declared stage.
	if next, end := compiled.Route("review", "pass"); next != "fix" || end {
		t.Fatalf("review -> %q, end=%v; want fix", next, end)
	}
}

// stubGate is a test-only gate evaluator, used to prove a new gate type is registered rather than coded.
type stubGate struct{ typ string }

func (g stubGate) Type() string              { return g.typ }
func (g stubGate) Behaviour() gate.Behaviour { return gate.Automated }

// AC-M18-1: every built-in gate type compiles, and a type with no registered evaluator is rejected at compile time.
func TestCompileRegistersGateTypes(t *testing.T) {
	for _, typ := range []string{
		"automated", "decision", "human-approval", "check",
		"verification-plan-review", "verified-checks", "unit-progress", "verification-candidate-review",
		"ticket-publication", "retrospective-review",
	} {
		w := wf(factoryv1.StageSpec{Name: "s", Gate: &factoryv1.GateSpec{Type: typ}})
		if _, err := Compile(w); err != nil {
			t.Fatalf("gate type %q did not compile: %v", typ, err)
		}
	}
	if _, err := Compile(wf(factoryv1.StageSpec{Name: "s", Gate: &factoryv1.GateSpec{Type: "not-a-gate"}})); err == nil {
		t.Fatal("expected an error for a gate type with no registered evaluator")
	}
}

// AC-M18-1: a new gate type is registered into a registry, not coded into the engine — it compiles and routes without a
// core edit.
func TestCompileWithACustomGateType(t *testing.T) {
	gates := gate.Default()
	gates.Register(stubGate{typ: "ship-review"})
	compiled, err := CompileWith(wf(
		factoryv1.StageSpec{Name: "ship", Gate: &factoryv1.GateSpec{Type: "ship-review"}},
		factoryv1.StageSpec{Name: "done"},
	), gates, nil)
	if err != nil {
		t.Fatalf("a registered gate type did not compile: %v", err)
	}
	ship, _ := compiled.Get("ship")
	if ship.GateBehaviour != gate.Automated {
		t.Fatalf("behaviour = %q, want automated (the registered behaviour)", ship.GateBehaviour)
	}
	if next, end := compiled.Route("ship", "pass"); next != "done" || end {
		t.Fatalf("ship -> %q, end=%v; want done (an automated-like gate advances)", next, end)
	}
	// The default registry does not know the custom type.
	if _, err := CompileWith(wf(factoryv1.StageSpec{Name: "ship", Gate: &factoryv1.GateSpec{Type: "ship-review"}}), gate.Default(), nil); err == nil {
		t.Fatal("the default registry should reject an unregistered type")
	}
}

// AC-M18-1: the remaining gate types route as their behaviour requires — a check gate with no named check advances like
// an automated gate, the unit barrier advances, and a review gate with no route ends the item.
func TestRouteGateBehaviours(t *testing.T) {
	compiled, err := Compile(wf(
		factoryv1.StageSpec{Name: "preflight", Gate: &factoryv1.GateSpec{Type: "verified-checks"}},
		factoryv1.StageSpec{Name: "implement", Gate: &factoryv1.GateSpec{Type: "unit-progress"}},
		factoryv1.StageSpec{Name: "review", Gate: &factoryv1.GateSpec{Type: "verification-plan-review"}},
		factoryv1.StageSpec{Name: "ship"},
	))
	if err != nil {
		t.Fatal(err)
	}
	// A verified-checks gate with no named check advances (nothing to run).
	if next, end := compiled.Route("preflight", "pass"); next != "implement" || end {
		t.Fatalf("preflight -> %q, end=%v; want implement", next, end)
	}
	// The unit barrier advances on the unit stage's completion outcome.
	if next, end := compiled.Route("implement", "complete"); next != "review" || end {
		t.Fatalf("implement -> %q, end=%v; want review", next, end)
	}
	// A review gate with no declared route ends the item.
	if _, end := compiled.Route("review", "approve"); !end {
		t.Fatal("a verification-plan-review gate with no route should end the item")
	}
}

// AC-M18-2: the compiler preserves a gate's criteria and role-based approvers (a gate is data, not a type the core
// switches on).
func TestCompilePreservesGateCriteriaAndRoles(t *testing.T) {
	compiled, err := Compile(wf(factoryv1.StageSpec{Name: "design", Gate: &factoryv1.GateSpec{
		Type:      "human-approval",
		Approvers: []factoryv1.ApproverSpec{{Role: "tech-lead"}},
		Criteria:  []string{"fits the spec"},
	}}))
	if err != nil {
		t.Fatal(err)
	}
	st, _ := compiled.Get("design")
	if st.Gate == nil || len(st.Gate.Criteria) != 1 || len(st.Gate.Approvers) != 1 || st.Gate.Approvers[0].Role != "tech-lead" {
		t.Fatalf("compiled gate = %+v, want the criteria and role", st.Gate)
	}
}
