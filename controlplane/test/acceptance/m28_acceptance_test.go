// Acceptance tests for M28 — planning decisions (ADR-0139).
// Registry: acceptance/criteria.yaml (ADR-0100).
package acceptance

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/controller"
	"github.com/ron96g/beltwise/controlplane/internal/decide"
	runtimepkg "github.com/ron96g/beltwise/controlplane/internal/runtime"
	"github.com/ron96g/beltwise/controlplane/internal/transcript"
	"github.com/ron96g/beltwise/controlplane/internal/ui"
)

func planWithDecisions(question string) string {
	plan := map[string]any{
		"summary": "Scope the cache.",
		"risks":   "Low.",
		"decisions": []map[string]any{
			{"id": "D1", "question": question, "options": []string{"per-namespace", "cluster-wide"},
				"recommendation": "per-namespace", "rationale": "Least privilege.", "required": true},
			{"id": "D2", "question": "Add a metric?", "options": []string{"yes", "no"},
				"recommendation": "yes", "rationale": "Observability.", "required": false},
		},
	}
	b, _ := json.Marshal(plan)
	return string(b)
}

func decisionsWorkflow() *factoryv1.Workflow {
	return workflowOf("plan-wf",
		stage("plan", func(s *factoryv1.StageSpec) {
			s.Steps = []factoryv1.StageStepSpec{{Name: "produce-plan", AgentRef: &factoryv1.LocalRef{Name: "planner"}, Outputs: []string{"implementation-plan"}}}
		}),
		stage("spec-review", func(s *factoryv1.StageSpec) {
			s.Gate = &factoryv1.GateSpec{Type: "human-approval", Routes: map[string]factoryv1.GateRoute{"approve": {Next: "build"}}}
		}),
		stage("build"),
	)
}

type decisionRig struct {
	c     client.Client
	dp    *runtimepkg.Fake
	base  string
	wi    *controller.WorkItemReconciler
	drive func(func(*factoryv1.WorkItem) bool) *factoryv1.WorkItem
}

func newDecisionRig(t *testing.T) *decisionRig {
	t.Helper()
	scheme := testScheme(t)
	c := testClient(t, scheme, decisionsWorkflow(), itemOf("item-p", "plan-wf"), artifactTypeResource(t, "implementation-plan"))
	dp := doneFake()
	dp.Result.Artifacts = []runtimepkg.Artifact{{Type: "implementation-plan", Format: "json", Content: planWithDecisions("Scope of the cache?")}}
	wi, ar := reconcilers(scheme, c, dp)
	ar.ArtifactTypes = artifactResolver(c)
	gates := &decide.Gates{Client: c}
	base := uiServer(t, &ui.Handler{Client: c, Recorder: transcript.NewMemory(), Namespace: "default", Decider: gates, Answerer: gates, DecisionAnswerer: gates})
	return &decisionRig{c: c, dp: dp, base: base, wi: wi, drive: func(stop func(*factoryv1.WorkItem) bool) *factoryv1.WorkItem {
		return drive(t, wi, ar, c, "item-p", stop)
	}}
}

func decisionClarifications(t *testing.T, c client.Client) []factoryv1.Clarification {
	t.Helper()
	var out []factoryv1.Clarification
	for _, cl := range listClarifications(t, c) {
		if len(cl.Spec.Decisions) > 0 {
			out = append(out, cl)
		}
	}
	return out
}

func plannerRuns(t *testing.T, c client.Client) []string {
	t.Helper()
	var out []string
	for _, r := range listAgentRuns(t, c) {
		if r.Spec.Step == "produce-plan" {
			out = append(out, r.Name)
		}
	}
	return out
}

// AC-M28-1: a plan with unresolved required decisions suspends the item with one decisions Clarification (structured
// decisions, labelled with the plan); answering re-runs the planner once with the answers as an input; a regenerated
// plan with the same decisions does not ask again, and the plan's gate still needs a human approval.
func TestAC_M28_1_PlanDecisionsAreAnsweredThenThePlanIsRegenerated(t *testing.T) {
	rig := newDecisionRig(t)
	rig.drive(reached("Blocked"))
	reconcileItem(t, rig.wi, "item-p")
	cls := decisionClarifications(t, rig.c)
	if len(cls) != 1 {
		t.Fatalf("decision clarifications = %d, want 1", len(cls))
	}
	cl := cls[0]
	if len(cl.Spec.Decisions) != 2 || !cl.Spec.Decisions[0].Required || cl.Spec.Decisions[0].Recommendation != "per-namespace" ||
		cl.Annotations[controller.DecisionArtifactAnnotation] == "" || len(cl.Spec.Questions) != 2 {
		t.Fatalf("clarification = %+v", cl)
	}
	if n := len(plannerRuns(t, rig.c)); n != 1 {
		t.Fatalf("planner runs before answering = %d", n)
	}

	body := `{"answers":[{"decisionId":"D1","choice":"other","note":"per-namespace, plus the leader-election namespace"}]}`
	if code, out := uiPostJSON(t, rig.base, "/api/v1/clarifications/"+cl.Name+"/answers", body); code != http.StatusOK {
		t.Fatalf("answer = %d: %s", code, out)
	}
	got := rig.drive(func(i *factoryv1.WorkItem) bool {
		return i.Status.Stage == "spec-review" && i.Status.Phase == "AwaitingApproval"
	})
	runs := plannerRuns(t, rig.c)
	if len(runs) != 2 {
		t.Fatalf("planner runs = %v, want 2 (one re-run)", runs)
	}
	spec, _ := rig.dp.Spec("default", "item-p", runs[len(runs)-1])
	delivered := false
	for _, in := range spec.Inputs {
		if in.Type == "decision-ledger" && strings.Contains(in.Content, "leader-election namespace") && strings.Contains(in.Content, "## D1") {
			delivered = true
		}
	}
	if !delivered {
		t.Fatalf("the re-run planner did not receive the answers: %+v", spec.Inputs)
	}
	if n := len(decisionClarifications(t, rig.c)); n != 1 {
		t.Fatalf("a regenerated plan with the same decisions asked again (%d clarifications)", n)
	}
	open := 0
	for _, a := range listApprovals(t, rig.c) {
		if a.Spec.Stage == "spec-review" && a.Spec.Decision == "" {
			open++
		}
	}
	if open != 1 || got.Status.Phase != "AwaitingApproval" {
		t.Fatalf("answering approved the plan: %d open approvals, phase %s", open, got.Status.Phase)
	}
}

// AC-M28-2: a regenerated plan whose required decision changed its question is asked again.
func TestAC_M28_2_AnsweredDecisionIsNotAskedAgain(t *testing.T) {
	rig := newDecisionRig(t)
	rig.drive(reached("Blocked"))
	cl := decisionClarifications(t, rig.c)[0]
	rig.dp.Result.Artifacts[0].Content = planWithDecisions("Scope of the cache and the watch?")
	if code, out := uiPostJSON(t, rig.base, "/api/v1/clarifications/"+cl.Name+"/answers", `{"answers":[{"decisionId":"D1","choice":"per-namespace"}]}`); code != http.StatusOK {
		t.Fatalf("answer = %d: %s", code, out)
	}
	// ADR-0149 supersedes ADR-0139's matching: a decision is decided by id, so a re-worded D1 is not asked again.
	got := rig.drive(reached("AwaitingApproval"))
	if n := len(decisionClarifications(t, rig.c)); n != 1 || got.Status.Stage != "spec-review" {
		t.Fatalf("decision clarifications = %d at %s, want 1 (never asked again)", n, got.Status.Stage)
	}
}

// AC-M28-3: the answers route validates a decision sheet: unknown decision, an option not offered, "other" without a
// note, a duplicate, a missing required decision and plain strings are 400; a valid answer is recorded with the
// console principal and the plain answers filled (optional decisions take their recommendation); a second answer 409.
func TestAC_M28_3_DecisionAnswersAreValidated(t *testing.T) {
	rig := newDecisionRig(t)
	rig.drive(reached("Blocked"))
	cl := decisionClarifications(t, rig.c)[0]
	path := "/api/v1/clarifications/" + cl.Name + "/answers"
	for _, body := range []string{
		`{"answers":[{"decisionId":"D9","choice":"yes"}]}`,
		`{"answers":[{"decisionId":"D1","choice":"maybe"}]}`,
		`{"answers":[{"decisionId":"D1","choice":"other"}]}`,
		`{"answers":[{"decisionId":"D1","choice":"per-namespace"},{"decisionId":"D1","choice":"cluster-wide"}]}`,
		`{"answers":[{"decisionId":"D2","choice":"no"}]}`,
		`{"answers":["per-namespace","yes"]}`,
	} {
		if code, out := uiPostJSON(t, rig.base, path, body); code != http.StatusBadRequest {
			t.Fatalf("%s = %d (%s), want 400", body, code, out)
		}
	}
	if code, out := uiPostJSON(t, rig.base, path, `{"answers":[{"decisionId":"D1","choice":"cluster-wide","note":"one cache"}]}`); code != http.StatusOK {
		t.Fatalf("valid = %d: %s", code, out)
	}
	got := decisionClarifications(t, rig.c)[0]
	if got.Spec.AnsweredBy != ui.ConsolePrincipal || len(got.Spec.DecisionAnswers) != 1 || len(got.Spec.Answers) != 2 ||
		got.Spec.Answers[1] != "(default) yes" {
		t.Fatalf("clarification = %+v", got.Spec)
	}
	if code, _ := uiPostJSON(t, rig.base, path, `{"answers":[{"decisionId":"D1","choice":"cluster-wide"}]}`); code != http.StatusConflict {
		t.Fatalf("second answer = %d, want 409", code)
	}
}
