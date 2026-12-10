// Acceptance tests for the remaining gate types as registered evaluators (M18, ADR-0117 §5): each compiles and routes
// per its declared behaviour, with no core edit. Registry: acceptance/criteria.yaml (ADR-0100).
package acceptance

import (
	"testing"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/checks"
)

// AC-M18-1: verification-plan-review is a registered gate evaluator with the human-review behaviour: it creates an
// Approval and suspends the item, and routes on the human's decision (approve follows the declared route, reject
// follows onReject).
func TestAC_M18_1_VerificationPlanReviewIsAHumanReview(t *testing.T) {
	scheme := testScheme(t)
	workflow := workflowOf("vpr",
		stage("spec-review", func(s *factoryv1.StageSpec) {
			s.Gate = &factoryv1.GateSpec{
				Type:      "verification-plan-review",
				Criteria:  []string{"Review the plan, scope and acceptance mappings"},
				Approvers: []factoryv1.ApproverSpec{{Role: "product-owner"}, {Role: "tech-lead"}},
				Routes:    map[string]factoryv1.GateRoute{"approve": {Next: "design"}},
				OnReject:  &factoryv1.GateRoute{Next: "plan"},
			}
		}),
		stage("plan"),
		stage("design"),
	)
	c := testClient(t, scheme, workflow, itemOf("item-1", "vpr"))
	wi, ar := reconcilers(scheme, c, doneFake())

	got := drive(t, wi, ar, c, "item-1", reached(factoryv1.WorkItemPhase("AwaitingApproval")))
	if got.Status.Stage != "spec-review" || got.Status.Phase != factoryv1.WorkItemPhase("AwaitingApproval") {
		t.Fatalf("stage/phase = %q/%q, want spec-review/AwaitingApproval", got.Status.Stage, got.Status.Phase)
	}
	approvals := listApprovals(t, c)
	if len(approvals) != 1 || len(approvals[0].Spec.Criteria) != 1 {
		t.Fatalf("approvals = %+v, want one with the gate's criteria", approvals)
	}

	// Approve: the declared route advances the item.
	approvals[0].Spec.Decision = "approve"
	if err := c.Update(t.Context(), &approvals[0]); err != nil {
		t.Fatal(err)
	}
	if got := drive(t, wi, ar, c, "item-1", atStage("design")); got.Status.Stage != "design" {
		t.Fatalf("stage = %q, want design after approval", got.Status.Stage)
	}

	// Reject: onReject sends the item back to plan.
	scheme2 := testScheme(t)
	c2 := testClient(t, scheme2, workflow, itemOf("item-1", "vpr"))
	wi2, ar2 := reconcilers(scheme2, c2, doneFake())
	drive(t, wi2, ar2, c2, "item-1", reached(factoryv1.WorkItemPhase("AwaitingApproval")))
	appr := listApprovals(t, c2)
	appr[0].Spec.Decision = "reject"
	if err := c2.Update(t.Context(), &appr[0]); err != nil {
		t.Fatal(err)
	}
	if got := drive(t, wi2, ar2, c2, "item-1", atStage("plan")); got.Status.Stage != "plan" {
		t.Fatalf("stage = %q, want plan after rejection", got.Status.Stage)
	}
}

// AC-M18-1: verification-candidate-review is a registered gate evaluator with the human-review behaviour: it creates an
// Approval and suspends the item, and a rejection follows onReject.
func TestAC_M18_1_VerificationCandidateReviewIsAHumanReview(t *testing.T) {
	scheme := testScheme(t)
	workflow := workflowOf("vcr",
		stage("code-review", func(s *factoryv1.StageSpec) {
			s.Gate = &factoryv1.GateSpec{
				Type:      "verification-candidate-review",
				Approvers: []factoryv1.ApproverSpec{{Role: "tech-lead"}},
				OnReject:  &factoryv1.GateRoute{Next: "implement"},
			}
		}),
		stage("implement"),
		stage("verify"),
	)
	c := testClient(t, scheme, workflow, itemOf("item-1", "vcr"))
	wi, ar := reconcilers(scheme, c, doneFake())

	got := drive(t, wi, ar, c, "item-1", reached(factoryv1.WorkItemPhase("AwaitingApproval")))
	if got.Status.Stage != "code-review" {
		t.Fatalf("stage = %q, want code-review (the candidate review suspends)", got.Status.Stage)
	}
	if approvals := listApprovals(t, c); len(approvals) != 1 {
		t.Fatalf("approvals = %d, want 1", len(approvals))
	}
}

// AC-M18-1: verified-checks is a registered gate evaluator with the check behaviour: with a named check it runs the
// CheckRun against the item's candidate commit and routes on the result.
func TestAC_M18_1_VerifiedChecksRunsTheNamedCheck(t *testing.T) {
	workflow := workflowOf("vc",
		stage("implement", func(s *factoryv1.StageSpec) { s.AgentRef = &factoryv1.LocalRef{Name: "developer"} }),
		stage("verify", func(s *factoryv1.StageSpec) {
			s.Gate = &factoryv1.GateSpec{Type: "verified-checks", Check: "unit-tests"}
		}),
		stage("ship"),
	)
	bundle, _ := m4Bundle(t)
	rig := newM4Rig(t, &checks.FakeExecutor{Result: &checks.Result{Passed: true, ExitCode: 0, Log: "ok"}},
		workflow, itemWithRepos("item-1", "vc", "repo-a"))
	rig.ar.Provider = fakeWithExport(bundle)

	got := driveM4(t, rig, "item-1", true, atStage("ship"))
	if got.Status.Stage != "ship" {
		t.Fatalf("stage = %q, want ship (the verified check advanced the item)", got.Status.Stage)
	}
	crs := listCheckRuns(t, rig.c)
	if len(crs) != 1 || crs[0].Spec.Check != "unit-tests" {
		t.Fatalf("check runs = %+v, want one unit-tests check", crs)
	}
	if got.Status.LastCheck == nil || got.Status.LastCheck.Result != factoryv1.CheckPass {
		t.Fatalf("lastCheck = %+v, want pass", got.Status.LastCheck)
	}
}

// AC-M18-1: verified-checks with no named check has nothing to run, so it advances like an automated gate (no CheckRun).
func TestAC_M18_1_VerifiedChecksWithNoCheckAdvances(t *testing.T) {
	scheme := testScheme(t)
	workflow := workflowOf("vc-none",
		stage("implement", func(s *factoryv1.StageSpec) { s.AgentRef = &factoryv1.LocalRef{Name: "developer"} }),
		stage("preflight", func(s *factoryv1.StageSpec) {
			s.Gate = &factoryv1.GateSpec{Type: "verified-checks"}
		}),
		stage("ship"),
	)
	c := testClient(t, scheme, workflow, itemOf("item-1", "vc-none"))
	wi, ar := reconcilers(scheme, c, doneFake())

	got := drive(t, wi, ar, c, "item-1", atStage("ship"))
	if got.Status.Stage != "ship" {
		t.Fatalf("stage = %q, want ship (a verified-checks gate with no check advances)", got.Status.Stage)
	}
	if crs := listCheckRuns(t, c); len(crs) != 0 {
		t.Fatalf("check runs = %+v, want none (nothing to run)", crs)
	}
}

// AC-M18-1: unit-progress is a registered gate evaluator with the unit-barrier behaviour: a plain stage with it advances
// to the next declared stage (the barrier itself is enforced by the unit stage).
func TestAC_M18_1_UnitProgressAdvances(t *testing.T) {
	scheme := testScheme(t)
	workflow := workflowOf("up",
		stage("implement", func(s *factoryv1.StageSpec) {
			s.AgentRef = &factoryv1.LocalRef{Name: "developer"}
			s.Gate = &factoryv1.GateSpec{Type: "unit-progress"}
		}),
		stage("code-review"),
	)
	c := testClient(t, scheme, workflow, itemOf("item-1", "up"))
	wi, ar := reconcilers(scheme, c, doneFake())

	got := drive(t, wi, ar, c, "item-1", atStage("code-review"))
	if got.Status.Stage != "code-review" {
		t.Fatalf("stage = %q, want code-review (the unit barrier advances)", got.Status.Stage)
	}
}
