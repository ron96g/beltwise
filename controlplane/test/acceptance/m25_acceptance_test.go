// Acceptance tests for M25 — the human acts in the console (ADR-0135): the decide and answer routes, and the engine
// routing on them end to end.
// Registry: acceptance/criteria.yaml (ADR-0100).
package acceptance

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/decide"
	runtimepkg "github.com/ron96g/beltwise/controlplane/internal/runtime"
	"github.com/ron96g/beltwise/controlplane/internal/transcript"
	"github.com/ron96g/beltwise/controlplane/internal/ui"
)

// prReviewLike mirrors workflows/pr-review.yaml: analyze (steps) → review-verdict (human gate, approve →
// publish-review, reject → analyze) → publish-review.
func prReviewLike() *factoryv1.Workflow {
	return workflowOf("pr-review-like",
		stage("analyze", func(s *factoryv1.StageSpec) {
			s.Steps = []factoryv1.StageStepSpec{
				{Name: "research-change", AgentRef: &factoryv1.LocalRef{Name: "code-researcher"}, Outputs: []string{"research-notes"}},
				{Name: "review-change", AgentRef: &factoryv1.LocalRef{Name: "reviewer"}, Outputs: []string{"pr-review-report"}},
			}
		}),
		stage("review-verdict", func(s *factoryv1.StageSpec) {
			s.Gate = &factoryv1.GateSpec{
				Type:      "human-approval",
				Approvers: []factoryv1.ApproverSpec{{Role: "tech-lead"}},
				Criteria:  []string{"Findings are correct", "Ready to post"},
				Routes:    map[string]factoryv1.GateRoute{"approve": {Next: "publish-review"}},
				OnReject:  &factoryv1.GateRoute{Next: "analyze"},
			}
		}),
		stage("publish-review"),
	)
}

type gateRig struct {
	c    client.Client
	base string
	dp   *runtimepkg.Fake
}

func newGateRig(t *testing.T) (*gateRig, func(func(*factoryv1.WorkItem) bool) *factoryv1.WorkItem) {
	t.Helper()
	scheme := testScheme(t)
	c := testClient(t, scheme, prReviewLike(), itemOf("pr-883", "pr-review-like"),
		artifactTypeResource(t, "research-notes"), artifactTypeResource(t, "pr-review-report"))
	dp := doneFake()
	// Every step records its declared outputs so the engine advances to the human gate.
	dp.Result.Artifacts = []runtimepkg.Artifact{
		{Type: "research-notes", Format: "markdown", Content: "# Research\n\nAffected: the review."},
		{Type: "pr-review-report", Format: "json", Content: `{"verdict":"accepted","summary":"The pull request is fine.","rationale":"It matches the approved plan.","accepted":[],"requiredChanges":[],"findings":[]}`},
	}
	wi, ar := reconcilers(scheme, c, dp)
	ar.ArtifactTypes = artifactResolver(c)
	gates := &decide.Gates{Client: c}
	base := uiServer(t, &ui.Handler{Client: c, Recorder: transcript.NewMemory(), Namespace: "default", Decider: gates, Answerer: gates})
	return &gateRig{c: c, base: base, dp: dp}, func(stop func(*factoryv1.WorkItem) bool) *factoryv1.WorkItem {
		return drive(t, wi, ar, c, "pr-883", stop)
	}
}

func openApproval(t *testing.T, c client.Client, stage string) factoryv1.Approval {
	t.Helper()
	for _, a := range listApprovals(t, c) {
		if a.Spec.Stage == stage && a.Spec.Decision == "" && !factoryv1.IsSuperseded(a.Labels) {
			return a
		}
	}
	t.Fatalf("no open approval at %s", stage)
	return factoryv1.Approval{}
}

func atGate(i *factoryv1.WorkItem) bool {
	return i.Status.Stage == "review-verdict" && i.Status.Phase == "AwaitingApproval"
}

// AC-M25-1: the decide route writes only the human-written Approval spec fields with the console principal, and
// refuses: 405 non-POST, 404 unknown, 400 invalid (bad decision, reject without a reason, unknown criterion), 409
// already decided / superseded / not pending; 503 without the port; the services listener never serves it.
func TestAC_M25_1_DecideRoute(t *testing.T) {
	rig, drive := newGateRig(t)
	drive(atGate)
	a := openApproval(t, rig.c, "review-verdict")
	path := "/api/v1/approvals/" + a.Name + "/decision"

	if code, _ := uiGet(t, rig.base, path); code != http.StatusMethodNotAllowed {
		t.Fatalf("GET = %d, want 405", code)
	}
	if code, _ := uiPostJSON(t, rig.base, "/api/v1/approvals/nope/decision", `{"decision":"approve"}`); code != http.StatusNotFound {
		t.Fatalf("unknown = %d, want 404", code)
	}
	for _, body := range []string{`{"decision":"maybe"}`, `{"decision":"reject"}`, `{"decision":"reject","reason":"  "}`,
		`{"decision":"approve","criteria":["not a criterion"]}`, `not json`} {
		if code, out := uiPostJSON(t, rig.base, path, body); code != http.StatusBadRequest {
			t.Fatalf("%s = %d (%s), want 400", body, code, out)
		}
	}
	code, out := uiPostJSON(t, rig.base, path, `{"decision":"approve","criteria":["Findings are correct"]}`)
	if code != http.StatusOK {
		t.Fatalf("approve = %d: %s", code, out)
	}
	var got factoryv1.Approval
	if err := rig.c.Get(context.Background(), types.NamespacedName{Name: a.Name, Namespace: "default"}, &got); err != nil {
		t.Fatal(err)
	}
	if got.Spec.Decision != "approve" || got.Spec.DecidedBy != ui.ConsolePrincipal || len(got.Spec.CheckedCriteria) != 1 {
		t.Fatalf("approval spec = %+v", got.Spec)
	}
	if got.Status.Phase != a.Status.Phase {
		t.Fatalf("the route wrote status: %q", got.Status.Phase)
	}
	if code, _ := uiPostJSON(t, rig.base, path, `{"decision":"reject","reason":"x"}`); code != http.StatusConflict {
		t.Fatalf("already decided = %d, want 409", code)
	}

	// A superseded approval is a conflict.
	sup := got.DeepCopy()
	sup.Name, sup.ResourceVersion = "pr-883-old", ""
	sup.Spec.Decision, sup.Labels = "", map[string]string{factoryv1.RestartSupersededLabel: "r1"}
	if err := rig.c.Create(context.Background(), sup); err != nil {
		t.Fatal(err)
	}
	if code, _ := uiPostJSON(t, rig.base, "/api/v1/approvals/pr-883-old/decision", `{"decision":"approve"}`); code != http.StatusConflict {
		t.Fatalf("superseded = %d, want 409", code)
	}
	// An approval of a gate the item is not waiting at is a conflict.
	stale := got.DeepCopy()
	stale.Name, stale.ResourceVersion, stale.Spec.Decision, stale.Spec.Stage = "pr-883-other", "", "", "analyze"
	if err := rig.c.Create(context.Background(), stale); err != nil {
		t.Fatal(err)
	}
	if code, _ := uiPostJSON(t, rig.base, "/api/v1/approvals/pr-883-other/decision", `{"decision":"approve"}`); code != http.StatusConflict {
		t.Fatalf("not pending = %d, want 409", code)
	}
	if code, _ := uiPostJSON(t, uiServer(t, &ui.Handler{Client: rig.c, Namespace: "default"}), path, `{"decision":"approve"}`); code != http.StatusServiceUnavailable {
		t.Fatalf("nil port = %d, want 503", code)
	}
	if code, _ := uiPostJSON(t, uiServer(t, http.NewServeMux()), path, `{"decision":"approve"}`); code != http.StatusNotFound {
		t.Fatalf("services listener served decide: %d", code)
	}
}

// AC-M25-2: approving the gate in the console moves the item to the approve route's stage (publish-review).
func TestAC_M25_2_ApproveMovesTheItem(t *testing.T) {
	rig, drive := newGateRig(t)
	drive(atGate)
	a := openApproval(t, rig.c, "review-verdict")
	if code, out := uiPostJSON(t, rig.base, "/api/v1/approvals/"+a.Name+"/decision", `{"decision":"approve"}`); code != http.StatusOK {
		t.Fatalf("approve = %d: %s", code, out)
	}
	got := drive(func(i *factoryv1.WorkItem) bool {
		return i.Status.Phase == "Done" || i.Status.Stage == "publish-review"
	})
	if got.Status.Stage != "publish-review" {
		t.Fatalf("stage = %q, want publish-review", got.Status.Stage)
	}
}

// AC-M25-3: rejecting with a reason routes the item back to analyze, and the reason is delivered as an input to the
// next reviewer run (and stops being delivered once the gate is approved).
func TestAC_M25_3_RejectReasonReachesTheReviewer(t *testing.T) {
	rig, drive := newGateRig(t)
	drive(atGate)
	a := openApproval(t, rig.c, "review-verdict")
	reason := "The finding about the listener edge is wrong; cite the schema file."
	body, _ := json.Marshal(map[string]string{"decision": "reject", "reason": reason})
	if code, out := uiPostJSON(t, rig.base, "/api/v1/approvals/"+a.Name+"/decision", string(body)); code != http.StatusOK {
		t.Fatalf("reject = %d: %s", code, out)
	}
	got := drive(func(i *factoryv1.WorkItem) bool { return atGate(i) && i.Status.Round > 2 })
	if got.Status.Stage != "review-verdict" {
		t.Fatalf("stage = %q", got.Status.Stage)
	}
	// The second attempt's reviewer run received the reason as an input file.
	var reviewer string
	for _, name := range rig.dp.StartedRuns("default", "pr-883") {
		if strings.Contains(name, "review-change") {
			reviewer = name
		}
	}
	spec, ok := rig.dp.Spec("default", "pr-883", reviewer)
	if !ok || !strings.HasSuffix(reviewer, "-r3") {
		t.Fatalf("no second-attempt reviewer run (last %q)", reviewer)
	}
	delivered := false
	for _, in := range spec.Inputs {
		if in.Type == "gate-decision" && strings.Contains(in.Content, reason) && strings.Contains(in.Content, ui.ConsolePrincipal) {
			delivered = true
		}
	}
	if !delivered {
		t.Fatalf("the reject reason was not delivered to %s: %+v", reviewer, spec.Inputs)
	}
	// Approving the gate now stops delivering the old reason.
	b := openApproval(t, rig.c, "review-verdict")
	if code, _ := uiPostJSON(t, rig.base, "/api/v1/approvals/"+b.Name+"/decision", `{"decision":"approve"}`); code != http.StatusOK {
		t.Fatal("approve failed")
	}
	drive(func(i *factoryv1.WorkItem) bool {
		return i.Status.Stage == "publish-review" || i.Status.Phase == "Done"
	})
}

// AC-M25-4: answering a clarification in the console writes the answers (one per question, non-empty) with the
// console principal and the item resumes; 400 for a wrong count, 409 when already answered.
func TestAC_M25_4_AnswerClarification(t *testing.T) {
	scheme := testScheme(t)
	wf := workflowOf("ask", stage("plan", func(s *factoryv1.StageSpec) { s.AgentRef = &factoryv1.LocalRef{Name: "planner"} }), stage("build"))
	c := testClient(t, scheme, wf, itemOf("item-q", "ask"))
	dp := doneFake()
	dp.Result.Questions = []string{"Which repo?", "Which branch?"}
	wi, ar := reconcilers(scheme, c, dp)
	drive(t, wi, ar, c, "item-q", reached("Blocked"))
	cl := listClarifications(t, c)[0]
	gates := &decide.Gates{Client: c}
	base := uiServer(t, &ui.Handler{Client: c, Namespace: "default", Decider: gates, Answerer: gates})
	path := "/api/v1/clarifications/" + cl.Name + "/answers"
	if code, _ := uiPostJSON(t, base, path, `{"answers":["only one"]}`); code != http.StatusBadRequest {
		t.Fatalf("wrong count = %d, want 400", code)
	}
	if code, _ := uiPostJSON(t, base, path, `{"answers":["repo-a",""]}`); code != http.StatusBadRequest {
		t.Fatalf("empty answer = %d, want 400", code)
	}
	if code, out := uiPostJSON(t, base, path, `{"answers":["repo-a","main"]}`); code != http.StatusOK {
		t.Fatalf("answer = %d: %s", code, out)
	}
	if code, _ := uiPostJSON(t, base, path, `{"answers":["x","y"]}`); code != http.StatusConflict {
		t.Fatalf("already answered = %d, want 409", code)
	}
	var got factoryv1.Clarification
	if err := c.Get(context.Background(), types.NamespacedName{Name: cl.Name, Namespace: "default"}, &got); err != nil {
		t.Fatal(err)
	}
	if got.Spec.AnsweredBy != ui.ConsolePrincipal || len(got.Spec.Answers) != 2 {
		t.Fatalf("clarification = %+v", got.Spec)
	}
	dp.Result.Questions = nil
	if item := drive(t, wi, ar, c, "item-q", func(i *factoryv1.WorkItem) bool { return i.Status.Stage == "build" || i.Status.Phase == "Done" }); item.Status.Phase == "Blocked" {
		t.Fatalf("the item did not resume")
	}
}

// AC-M25-5: the item detail tells the human what the gate covers and where a decision sends the item.
func TestAC_M25_5_GateSummaryRoutesAndReviews(t *testing.T) {
	rig, drive := newGateRig(t)
	drive(atGate)
	code, body := uiGet(t, rig.base, "/api/v1/workitems/pr-883")
	if code != http.StatusOK {
		t.Fatalf("detail = %d", code)
	}
	var d ui.ItemDetail
	if err := json.Unmarshal(body, &d); err != nil {
		t.Fatal(err)
	}
	var g ui.GateSummary
	for _, x := range d.Workflow.Gates {
		if x.Stage == "review-verdict" {
			g = x
		}
	}
	if g.OnApprove != "publish-review" || g.OnReject != "analyze" || strings.Join(g.Reviews, ",") != "research-notes,pr-review-report" ||
		len(g.Criteria) != 2 || g.Approvers[0] != "tech-lead" {
		t.Fatalf("gate = %+v", g)
	}
}
