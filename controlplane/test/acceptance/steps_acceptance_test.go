// Acceptance tests for multi-step stages and loops: the engine runs one AgentRun per ordered step, a step's outcome
// feeds the stage's gate, and a stage's loop returns the item bounded by maxAttempts (M17, ADR-0117 §3/§4).
// Registry: acceptance/criteria.yaml (ADR-0100).
package acceptance

import (
	"context"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/agent"
	"github.com/ron96g/beltwise/controlplane/internal/checks"
	runtimepkg "github.com/ron96g/beltwise/controlplane/internal/runtime"
	"github.com/ron96g/beltwise/controlplane/internal/skill"
)

// stepAgent is a minimal Agent definition for a step's agent.
func stepAgent(name, prompt string, tier string) *factoryv1.Agent {
	a := &factoryv1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"},
		Spec:       factoryv1.AgentSpec{Role: name, Prompt: prompt},
	}
	if tier != "" {
		a.Spec.Model = &factoryv1.AgentModel{Tier: tier}
	}
	return a
}

// runsAtStage returns the item's AgentRuns whose workflow stage is stage.
func runsAtStage(t *testing.T, c client.Client, stage string) []factoryv1.AgentRun {
	t.Helper()
	var out []factoryv1.AgentRun
	for _, run := range listAgentRuns(t, c) {
		if run.Spec.Stage == stage {
			out = append(out, run)
		}
	}
	return out
}

// AC-M17-1: a stage declares ordered steps[]; the engine runs one AgentRun per step, in order, each with its own agent,
// skills, inputs and outputs. A single-agent stage (no steps) keeps working unchanged.
func TestAC_M17_1_StageRunsOneRunPerStepInOrder(t *testing.T) {
	scheme := testScheme(t)
	workflow := workflowOf("steps",
		stage("build", func(s *factoryv1.StageSpec) {
			s.Steps = []factoryv1.StageStepSpec{
				{
					Name:     "draft",
					AgentRef: &factoryv1.LocalRef{Name: "developer"},
					// The step's own tier overrides the agent's (rule 17).
					Model:   &factoryv1.StepModel{Tier: "coding"},
					Inputs:  []string{"spec"},
					Outputs: []string{"implementation-plan"},
				},
				{
					Name:      "polish",
					AgentRef:  &factoryv1.LocalRef{Name: "reviewer"},
					SkillRefs: []factoryv1.LocalRef{{Name: "implementation-planning"}},
					Inputs:    []string{"implementation-plan"},
					Outputs:   []string{"implementation-plan"},
					Outcomes:  []string{"pass", "changes-requested"},
				},
			}
		}),
		stage("ship"),
	)
	planning := &factoryv1.Skill{
		ObjectMeta: metav1.ObjectMeta{Name: "implementation-planning", Namespace: "default"},
		Spec:       factoryv1.SkillSpec{Description: "planning", Instructions: "research first"},
	}
	// The upstream artifact the draft step consumes.
	specArtifact := &factoryv1.Artifact{
		ObjectMeta: metav1.ObjectMeta{Name: "item-1-spec", Namespace: "default"},
		Spec: factoryv1.ArtifactSpec{
			WorkItemRef:     factoryv1.LocalRef{Name: "item-1"},
			Stage:           "triage",
			ArtifactTypeRef: factoryv1.LocalRef{Name: "spec"},
			Content:         "the approved specification body",
		},
	}
	c := testClient(t, scheme,
		artifactTypeResource(t, "spec"),
		artifactTypeResource(t, "implementation-plan"),
		workflow,
		stepAgent("developer", "developer system prompt", "reasoning"),
		stepAgent("reviewer", "reviewer system prompt", ""),
		planning,
		specArtifact,
		itemOf("item-1", "steps"),
	)

	dp := runtimepkg.NewFake()
	dp.Done = true
	dp.Result = runtimepkg.RunResult{Status: runtimepkg.RunSucceeded, Outcome: "pass",
		Artifacts: []runtimepkg.Artifact{{Type: "implementation-plan", Format: "json", Content: planImplementationPlan}}}
	wi, ar := reconcilers(scheme, c, dp)
	ar.Agents = &agent.K8sResolver{Client: c, Namespace: "default"}
	ar.Skills = &skill.K8sResolver{Client: c, Namespace: "default"}
	ar.ArtifactTypes = artifactResolver(c)

	drive(t, wi, ar, c, "item-1", atStage("ship"))

	// One AgentRun per step, started in declaration order.
	order := dp.StartedRuns("default", "item-1")
	if len(order) != 2 || order[0] != "item-1-build-draft-r1" || order[1] != "item-1-build-polish-r1" {
		t.Fatalf("run order = %v, want draft then polish", order)
	}
	byStep := map[string]factoryv1.AgentRun{}
	for _, run := range listAgentRuns(t, c) {
		byStep[run.Spec.Step] = run
	}
	draft, polish := byStep["draft"], byStep["polish"]
	// Each step has its own agent.
	if draft.Spec.AgentRef.Name != "developer" || polish.Spec.AgentRef.Name != "reviewer" {
		t.Fatalf("step agents = %q/%q, want developer/reviewer", draft.Spec.AgentRef.Name, polish.Spec.AgentRef.Name)
	}
	// Each step has its own inputs and outputs.
	if len(draft.Spec.Inputs) != 1 || draft.Spec.Inputs[0] != "spec" {
		t.Fatalf("draft inputs = %v, want [spec]", draft.Spec.Inputs)
	}
	if len(polish.Spec.Inputs) != 1 || polish.Spec.Inputs[0] != "implementation-plan" {
		t.Fatalf("polish inputs = %v, want [implementation-plan]", polish.Spec.Inputs)
	}
	if len(polish.Spec.Outputs) != 1 || polish.Spec.Outputs[0] != "implementation-plan" {
		t.Fatalf("polish outputs = %v, want [implementation-plan]", polish.Spec.Outputs)
	}
	// Each step has its own skills.
	if len(polish.Spec.SkillRefs) != 1 || polish.Spec.SkillRefs[0].Name != "implementation-planning" {
		t.Fatalf("polish skills = %v, want [implementation-planning]", polish.Spec.SkillRefs)
	}
	if len(draft.Spec.SkillRefs) != 0 {
		t.Fatalf("draft skills = %v, want none (it declares none)", draft.Spec.SkillRefs)
	}

	// The run jobs carry each step's own agent and tier, and the step's skills are delivered.
	draftJob, ok := dp.Spec("default", "item-1", "item-1-build-draft-r1")
	if !ok {
		t.Fatal("the draft run was not started")
	}
	if draftJob.Agent.ID != "developer" || draftJob.Agent.System != "developer system prompt" {
		t.Fatalf("draft job agent = %+v, want developer", draftJob.Agent)
	}
	if draftJob.Model.Name != "tier:coding" {
		t.Fatalf("draft job model = %q, want the step's tier tier:coding", draftJob.Model.Name)
	}
	polishJob, ok := dp.Spec("default", "item-1", "item-1-build-polish-r1")
	if !ok {
		t.Fatal("the polish run was not started")
	}
	if polishJob.Agent.ID != "reviewer" {
		t.Fatalf("polish job agent = %+v, want reviewer", polishJob.Agent)
	}
	if len(polishJob.Skills) != 1 || polishJob.Skills[0].ID != "implementation-planning" {
		t.Fatalf("polish job skills = %+v, want the step's skill delivered", polishJob.Skills)
	}
	// The step's declared outcomes are delivered in its task, so the agent is told which outcomes it may report.
	if !strings.Contains(polishJob.Task.User, "changes-requested") {
		t.Fatalf("polish task = %q, want it to name the step's declared outcomes", polishJob.Task.User)
	}
	if !strings.Contains(draftJob.Task.User, "draft") {
		t.Fatalf("draft task = %q, want it to name the step", draftJob.Task.User)
	}

	// A single-agent stage (no steps) still creates one run, carrying the stage name as its step.
	scheme2 := testScheme(t)
	plain := workflowOf("plain", stage("implement", func(s *factoryv1.StageSpec) { s.AgentRef = &factoryv1.LocalRef{Name: "developer"} }))
	c2 := testClient(t, scheme2, plain, stepAgent("developer", "developer system prompt", ""), itemOf("item-1", "plain"))
	dp2 := runtimepkg.NewFake()
	dp2.Done = true
	dp2.Result = runtimepkg.RunResult{Status: runtimepkg.RunSucceeded, Outcome: "pass"}
	wi2, ar2 := reconcilers(scheme2, c2, dp2)
	ar2.Agents = &agent.K8sResolver{Client: c2, Namespace: "default"}
	drive(t, wi2, ar2, c2, "item-1", reached(factoryv1.WorkItemPhase("Done")))
	runs := listAgentRuns(t, c2)
	if len(runs) != 1 || runs[0].Spec.Step != "implement" || runs[0].Spec.AgentRef.Name != "developer" {
		t.Fatalf("single-agent stage runs = %+v, want one run for the implement stage", runs)
	}
}

// AC-M17-2: a step's outcome is recorded and the stage's gate routes on it — the last step's outcome decides where the
// item goes.
func TestAC_M17_2_StepOutcomeRoutesTheStageGate(t *testing.T) {
	scheme := testScheme(t)
	workflow := workflowOf("step-route",
		stage("implement", func(s *factoryv1.StageSpec) {
			s.Steps = []factoryv1.StageStepSpec{
				{Name: "draft", AgentRef: &factoryv1.LocalRef{Name: "developer"}},
				{Name: "review", AgentRef: &factoryv1.LocalRef{Name: "reviewer"}, Outcomes: []string{"pass", "fail"}},
			}
			s.Gate = &factoryv1.GateSpec{Type: "decision", Routes: map[string]factoryv1.GateRoute{
				"pass": {Next: "ship"},
				"fail": {Next: "fix"},
			}}
		}),
		stage("ship"),
		stage("fix"),
	)
	c := testClient(t, scheme,
		workflow,
		stepAgent("developer", "developer system prompt", ""),
		stepAgent("reviewer", "reviewer system prompt", ""),
		itemOf("item-1", "step-route"),
	)

	dp := runtimepkg.NewFake()
	dp.Done = true
	dp.Result = runtimepkg.RunResult{Status: runtimepkg.RunSucceeded, Outcome: "pass"}
	// The last step reports fail, so the stage's gate must route to fix.
	dp.Results = map[string]runtimepkg.RunResult{
		"item-1-implement-review-r1": {Status: runtimepkg.RunSucceeded, Outcome: "fail"},
	}
	wi, ar := reconcilers(scheme, c, dp)
	ar.Agents = &agent.K8sResolver{Client: c, Namespace: "default"}

	got := drive(t, wi, ar, c, "item-1", atStage("fix"))
	if got.Status.Stage != "fix" {
		t.Fatalf("stage = %q, want fix (the last step reported fail)", got.Status.Stage)
	}
	if got.Status.LastOutcome != "fail" {
		t.Fatalf("lastOutcome = %q, want fail", got.Status.LastOutcome)
	}
	// The step's outcome is recorded on its run (the reported result is what the gate routes on).
	runs := listAgentRuns(t, c)
	var review *factoryv1.AgentRun
	for i := range runs {
		if runs[i].Spec.Step == "review" {
			review = &runs[i]
		}
	}
	if review == nil || review.Status.Result == nil || review.Status.Result.Outcome != "fail" {
		t.Fatalf("review run = %+v, want its outcome recorded as fail", review)
	}
}

// AC-M17-3: a stage loop (when/goto/maxAttempts) returns the item to the named stage when the step's outcome matches,
// bounded by maxAttempts — a matching loop loops, and exceeding the bound fails the item visibly.
// AC-C18-6: exhausting the outcome loop blocks the item (ADR-0156).
func TestAC_M17_3_LoopReturnsAndIsBounded(t *testing.T) {
	// Part A: the loop returns the item to `implement`; a later outcome advances to ship.
	scheme := testScheme(t)
	workflow := workflowOf("loop",
		stage("implement", func(s *factoryv1.StageSpec) { s.AgentRef = &factoryv1.LocalRef{Name: "developer"} }),
		stage("review", func(s *factoryv1.StageSpec) {
			s.AgentRef = &factoryv1.LocalRef{Name: "reviewer"}
			s.Loop = &factoryv1.StageLoopSpec{
				When:        &factoryv1.LoopWhenSpec{Outcome: "changes-requested"},
				Goto:        "implement",
				MaxAttempts: 2,
			}
		}),
		stage("ship"),
	)
	c := testClient(t, scheme,
		workflow,
		stepAgent("developer", "developer system prompt", ""),
		stepAgent("reviewer", "reviewer system prompt", ""),
		itemOf("item-1", "loop"),
	)
	dp := runtimepkg.NewFake()
	dp.Done = true
	dp.Result = runtimepkg.RunResult{Status: runtimepkg.RunSucceeded, Outcome: "pass"}
	// The first review asks for changes; the second (after the loop) passes.
	dp.Results = map[string]runtimepkg.RunResult{
		"item-1-review-r2": {Status: runtimepkg.RunSucceeded, Outcome: "changes-requested"},
		"item-1-review-r4": {Status: runtimepkg.RunSucceeded, Outcome: "pass"},
	}
	wi, ar := reconcilers(scheme, c, dp)
	ar.Agents = &agent.K8sResolver{Client: c, Namespace: "default"}

	got := drive(t, wi, ar, c, "item-1", atStage("ship"))
	if got.Status.Stage != "ship" {
		t.Fatalf("stage = %q, want ship after the loop resolved", got.Status.Stage)
	}
	// The item looped back: implement ran twice, review ran twice.
	if n := len(runsAtStage(t, c, "implement")); n != 2 {
		t.Fatalf("implement runs = %d, want 2 (the loop returned the item to implement)", n)
	}
	if n := len(runsAtStage(t, c, "review")); n != 2 {
		t.Fatalf("review runs = %d, want 2", n)
	}

	// Part B: exceeding maxAttempts fails the item visibly, never silently.
	scheme2 := testScheme(t)
	bounded := workflowOf("loop-bounded",
		stage("implement", func(s *factoryv1.StageSpec) { s.AgentRef = &factoryv1.LocalRef{Name: "developer"} }),
		stage("review", func(s *factoryv1.StageSpec) {
			s.AgentRef = &factoryv1.LocalRef{Name: "reviewer"}
			s.Loop = &factoryv1.StageLoopSpec{
				When:        &factoryv1.LoopWhenSpec{Outcome: "changes-requested"},
				Goto:        "implement",
				MaxAttempts: 1,
			}
		}),
		stage("ship"),
	)
	c2 := testClient(t, scheme2,
		bounded,
		stepAgent("developer", "developer system prompt", ""),
		stepAgent("reviewer", "reviewer system prompt", ""),
		itemOf("item-1", "loop-bounded"),
	)
	dp2 := runtimepkg.NewFake()
	dp2.Done = true
	dp2.Result = runtimepkg.RunResult{Status: runtimepkg.RunSucceeded, Outcome: "pass"}
	// The review always asks for changes, so the loop can never resolve.
	dp2.Results = map[string]runtimepkg.RunResult{
		"item-1-review-r2": {Status: runtimepkg.RunSucceeded, Outcome: "changes-requested"},
		"item-1-review-r4": {Status: runtimepkg.RunSucceeded, Outcome: "changes-requested"},
	}
	wi2, ar2 := reconcilers(scheme2, c2, dp2)
	ar2.Agents = &agent.K8sResolver{Client: c2, Namespace: "default"}

	gotB := drive(t, wi2, ar2, c2, "item-1", reached(factoryv1.WorkItemPhase("Blocked")))
	if gotB.Status.Phase != factoryv1.WorkItemPhase("Blocked") {
		t.Fatalf("phase = %q, want Blocked (the loop used all its attempts, ADR-0156)", gotB.Status.Phase)
	}
	if !strings.Contains(gotB.Status.Message, "used all") {
		t.Fatalf("message = %q, want it to name the loop limit", gotB.Status.Message)
	}
	if n := len(runsAtStage(t, c2, "review")); n != 2 {
		t.Fatalf("review runs = %d, want 2 (the bound was reached, not exceeded silently)", n)
	}
}

// AC-M17-1: a stage with steps and a human-approval gate runs its steps first and only then suspends for approval — the
// gate never pre-empts the stage's work.
func TestAC_M17_1_StepsRunBeforeAHumanApprovalGate(t *testing.T) {
	scheme := testScheme(t)
	workflow := workflowOf("steps-approve",
		stage("plan", func(s *factoryv1.StageSpec) {
			s.Steps = []factoryv1.StageStepSpec{
				{Name: "draft", AgentRef: &factoryv1.LocalRef{Name: "developer"}},
				{Name: "polish", AgentRef: &factoryv1.LocalRef{Name: "reviewer"}, Outcomes: []string{"pass"}},
			}
			s.Gate = &factoryv1.GateSpec{
				Type:      "human-approval",
				Approvers: []factoryv1.ApproverSpec{{Role: "owner"}},
				Routes:    map[string]factoryv1.GateRoute{"approve": {Next: "build"}},
			}
		}),
		stage("build"),
	)
	c := testClient(t, scheme, workflow,
		stepAgent("developer", "developer system prompt", ""),
		stepAgent("reviewer", "reviewer system prompt", ""),
		itemOf("item-1", "steps-approve"),
	)
	dp := runtimepkg.NewFake()
	dp.Done = true
	dp.Result = runtimepkg.RunResult{Status: runtimepkg.RunSucceeded, Outcome: "pass"}
	wi, ar := reconcilers(scheme, c, dp)
	ar.Agents = &agent.K8sResolver{Client: c, Namespace: "default"}

	got := drive(t, wi, ar, c, "item-1", reached(factoryv1.WorkItemPhase("AwaitingApproval")))
	if got.Status.Phase != factoryv1.WorkItemPhase("AwaitingApproval") {
		t.Fatalf("phase = %q, want AwaitingApproval", got.Status.Phase)
	}
	// Both steps ran before the item suspended at the gate.
	if n := len(runsAtStage(t, c, "plan")); n != 2 {
		t.Fatalf("plan runs = %d, want 2 (the steps must run before the gate suspends the item)", n)
	}
	approvals := listApprovals(t, c)
	if len(approvals) != 1 {
		t.Fatalf("approvals = %d, want 1", len(approvals))
	}

	// Approving resumes the item past the gate.
	approvals[0].Spec.Decision = "approve"
	if err := c.Update(context.Background(), &approvals[0]); err != nil {
		t.Fatal(err)
	}
	got = drive(t, wi, ar, c, "item-1", atStage("build"))
	if got.Status.Stage != "build" {
		t.Fatalf("stage = %q, want build after the approval", got.Status.Stage)
	}
}

// AC-M17-2: a stage with steps and a check gate runs its steps first and then runs the check against the steps' candidate
// commit — the gate applies after the work, and the item routes on the check's result.
func TestAC_M17_2_StepsRunThenTheCheckGate(t *testing.T) {
	workflow := workflowOf("steps-check",
		stage("implement", func(s *factoryv1.StageSpec) {
			s.Steps = []factoryv1.StageStepSpec{
				{Name: "draft", AgentRef: &factoryv1.LocalRef{Name: "developer"}},
				{Name: "polish", AgentRef: &factoryv1.LocalRef{Name: "reviewer"}, Outcomes: []string{"pass"}},
			}
			s.Gate = &factoryv1.GateSpec{Type: "check", Check: "unit-tests"}
		}),
		stage("ship"),
	)
	bundle, _ := m4Bundle(t)
	rig := newM4Rig(t, &checks.FakeExecutor{Result: &checks.Result{Passed: true, ExitCode: 0, Log: "ok"}},
		workflow, itemWithRepos("item-1", "steps-check", "repo-a"))
	rig.ar.Provider = fakeWithExport(bundle)

	got := driveM4(t, rig, "item-1", true, atStage("ship"))
	if got.Status.Stage != "ship" {
		t.Fatalf("stage = %q, want ship (the check gate advanced after the steps)", got.Status.Stage)
	}
	// Both steps ran, and the check ran against their candidate commit.
	if n := len(runsAtStage(t, rig.c, "implement")); n != 2 {
		t.Fatalf("implement runs = %d, want 2 (the steps must run before the check)", n)
	}
	if checks := listCheckRuns(t, rig.c); len(checks) != 1 {
		t.Fatalf("check runs = %d, want 1 (the check gate ran after the steps)", len(checks))
	}
	if got.Status.LastCheck == nil || got.Status.LastCheck.Result != factoryv1.CheckPass {
		t.Fatalf("lastCheck = %+v, want unit-tests/pass", got.Status.LastCheck)
	}
}

// AC-M17-2: a step that declares outcomes must report one of them; an outcome outside the list fails the item visibly,
// never silently routed.
func TestAC_M17_2_StepOutcomeOutsideItsDeclaredOutcomesFailsTheItem(t *testing.T) {
	scheme := testScheme(t)
	workflow := workflowOf("step-outcome",
		stage("review", func(s *factoryv1.StageSpec) {
			s.Steps = []factoryv1.StageStepSpec{
				{Name: "assess", AgentRef: &factoryv1.LocalRef{Name: "reviewer"}, Outcomes: []string{"pass", "changes-requested"}},
			}
		}),
		stage("ship"),
	)
	c := testClient(t, scheme, workflow, stepAgent("reviewer", "reviewer system prompt", ""), itemOf("item-1", "step-outcome"))
	dp := runtimepkg.NewFake()
	dp.Done = true
	dp.Result = runtimepkg.RunResult{Status: runtimepkg.RunSucceeded, Outcome: "bogus"}
	wi, ar := reconcilers(scheme, c, dp)
	ar.Agents = &agent.K8sResolver{Client: c, Namespace: "default"}

	got := drive(t, wi, ar, c, "item-1", reached(factoryv1.WorkItemPhase("Failed")))
	if got.Status.Phase != factoryv1.WorkItemPhase("Failed") {
		t.Fatalf("phase = %q, want Failed (the step reported an outcome outside its declared outcomes)", got.Status.Phase)
	}
	if !strings.Contains(got.Status.Message, "bogus") {
		t.Fatalf("message = %q, want it to name the rejected outcome", got.Status.Message)
	}
}
