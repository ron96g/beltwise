// Acceptance tests for C12 — answered decisions stay decided (ADR-0149). Registry: acceptance/criteria.yaml.
package acceptance

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/mcp"
	"github.com/ron96g/beltwise/controlplane/internal/planvalidate"
	"github.com/ron96g/beltwise/controlplane/internal/tokens"
	"github.com/ron96g/beltwise/controlplane/internal/tools"
	"github.com/ron96g/beltwise/controlplane/internal/transcript"
)

func decision(id string, required bool) map[string]any {
	return map[string]any{"id": id, "question": "Decide " + id + "?", "options": []string{"a", "b"}, "recommendation": "a",
		"rationale": "Why " + id + ".", "required": required}
}

func planJSON(decisions []map[string]any, resolved []map[string]any) string {
	p := map[string]any{"risks": "Low.", "decisions": decisions}
	if resolved != nil {
		p["resolved"] = resolved
	}
	b, _ := json.Marshal(p)
	return string(b)
}

func openDecisionIDs(cl factoryv1.Clarification) []string {
	var ids []string
	for _, d := range cl.Spec.Decisions {
		ids = append(ids, d.ID)
	}
	return ids
}

// AC-C12-1: the live sequence — D1–D3 answered; a regenerated plan that still lists them (and a new required D4) asks
// only D4; D4 answered "other"; a plan with D1–D4 still listed plus a new required D5 asks only D5. The item detail
// exposes the decision ledger (newest answer per id) read-only.
func TestAC_C12_1_AnsweredDecisionsAreNeverAskedAgain(t *testing.T) {
	rig := newDecisionRig(t)
	rig.dp.Result.Artifacts[0].Content = planJSON([]map[string]any{decision("D1", true), decision("D2", true), decision("D3", true)}, nil)
	rig.drive(reached("Blocked"))
	answer := func(name, body string) {
		t.Helper()
		if code, out := uiPostJSON(t, rig.base, "/api/v1/clarifications/"+name+"/answers", body); code != http.StatusOK {
			t.Fatalf("answer %s = %d %s", name, code, out)
		}
	}
	first := decisionClarifications(t, rig.c)[0]
	rig.dp.Result.Artifacts[0].Content = planJSON([]map[string]any{decision("D1", false), decision("D2", false), decision("D3", false), decision("D4", true)}, nil)
	answer(first.Name, `{"answers":[{"decisionId":"D1","choice":"a"},{"decisionId":"D2","choice":"b"},{"decisionId":"D3","choice":"a"}]}`)
	rig.drive(func(i *factoryv1.WorkItem) bool {
		return i.Status.Phase == "Blocked" && len(decisionClarifications(t, rig.c)) == 2
	})
	second := decisionClarifications(t, rig.c)[1]
	if ids := openDecisionIDs(second); strings.Join(ids, ",") != "D4" {
		t.Fatalf("second sheet asks %v, want only D4", ids)
	}

	rig.dp.Result.Artifacts[0].Content = planJSON([]map[string]any{decision("D1", false), decision("D2", false), decision("D3", false),
		decision("D4", false), decision("D5", true)}, nil)
	answer(second.Name, `{"answers":[{"decisionId":"D4","choice":"other","note":"use the migration job"}]}`)
	rig.drive(func(i *factoryv1.WorkItem) bool {
		return i.Status.Phase == "Blocked" && len(decisionClarifications(t, rig.c)) == 3
	})
	third := decisionClarifications(t, rig.c)[2]
	if ids := openDecisionIDs(third); strings.Join(ids, ",") != "D5" {
		t.Fatalf("third sheet asks %v, want only D5", ids)
	}

	_, out := uiGet(t, rig.base, "/api/v1/workitems/item-p")
	var d struct {
		DecisionLedger []struct{ ID, Choice, Note string } `json:"decisionLedger"`
	}
	_ = json.Unmarshal(out, &d)
	if len(d.DecisionLedger) != 4 || d.DecisionLedger[3].ID != "D4" || d.DecisionLedger[3].Choice != "other" || d.DecisionLedger[3].Note != "use the migration job" {
		t.Fatalf("ledger = %+v", d.DecisionLedger)
	}
}

// AC-C12-2: live recovery — an open decisions Clarification that still asks decided decisions (D1–D4 decided, D5 new)
// accepts an answer to D5 alone (the decided ones are recorded "(decided earlier)"), and the stage re-runs.
func TestAC_C12_2_AnOpenSheetWithDecidedDecisionsNeedsOnlyTheOpenOnes(t *testing.T) {
	rig := newDecisionRig(t)
	rig.dp.Result.Artifacts[0].Content = planJSON([]map[string]any{decision("D1", true)}, nil)
	rig.drive(reached("Blocked"))
	first := decisionClarifications(t, rig.c)[0]
	rig.dp.Result.Artifacts[0].Content = planJSON([]map[string]any{decision("D1", true), decision("D5", true)}, nil)
	if code, out := uiPostJSON(t, rig.base, "/api/v1/clarifications/"+first.Name+"/answers", `{"answers":[{"decisionId":"D1","choice":"b"}]}`); code != http.StatusOK {
		t.Fatalf("answer = %d %s", code, out)
	}
	// A pre-ADR-0149 sheet asking D1 again (as the live r31 does), created as the old engine did.
	stale := factoryv1.Clarification{ObjectMeta: metav1.ObjectMeta{Name: "item-p-plan-decisions-stale", Namespace: "default"},
		Spec: factoryv1.ClarificationSpec{WorkItemRef: factoryv1.LocalRef{Name: "item-p"}, Stage: "plan", Questions: []string{"Decide D1?", "Decide D5?"},
			Decisions: []factoryv1.DecisionQuestion{{ID: "D1", Question: "Decide D1?", Options: []string{"a", "b"}, Required: true},
				{ID: "D5", Question: "Decide D5?", Options: []string{"a", "b"}, Required: true}}}}
	if err := rig.c.Create(context.Background(), &stale); err != nil {
		t.Fatal(err)
	}
	rig.drive(func(i *factoryv1.WorkItem) bool { return i.Status.Phase == "Blocked" && i.Status.Round > 1 })
	if code, out := uiPostJSON(t, rig.base, "/api/v1/clarifications/"+stale.Name+"/answers", `{"answers":[{"decisionId":"D5","choice":"a"}]}`); code != http.StatusOK {
		t.Fatalf("answering only D5 = %d %s", code, out)
	}
	var got factoryv1.Clarification
	for _, c := range listClarifications(t, rig.c) {
		if c.Name == stale.Name {
			got = c
		}
	}
	if len(got.Spec.Answers) != 2 || got.Spec.Answers[0] != "(decided earlier) b" {
		t.Fatalf("answers = %v", got.Spec.Answers)
	}
}

// AC-C12-3: publish refuses a plan that re-opens a decided decision (naming the human's answer), a resolved entry that
// is not the human's verbatim choice or not a human decision, and a plan that drops a decided one; a plan with the
// decided ones under `resolved` (verbatim) and only open ones in `decisions` is accepted.
func TestAC_C12_3_PublishKeepsDecidedDecisionsDecided(t *testing.T) {
	answered := &factoryv1.Clarification{ObjectMeta: metav1.ObjectMeta{Name: "item-1-plan-decisions-r1", Namespace: "default"},
		Spec: factoryv1.ClarificationSpec{WorkItemRef: factoryv1.LocalRef{Name: "item-1"}, Stage: "plan",
			Decisions:       []factoryv1.DecisionQuestion{{ID: "D4", Question: "Rollout?", Options: []string{"a", "b"}, Required: true}},
			DecisionAnswers: []factoryv1.DecisionAnswer{{DecisionID: "D4", Choice: "other", Note: "use the migration job"}}, AnsweredBy: "console"}}
	run := planRun("run-1", "plan")
	c := testClient(t, testScheme(t), artifactTypeResource(t, "implementation-plan"), planItem("item-1"), run, answered)
	issuer := tokens.NewIssuer()
	surface := tools.NewSurface(transcript.NewMemory())
	v := &planvalidate.Validator{Client: c}
	surface.Register(tools.PublishArtifactDescriptor(), (&tools.ArtifactPublisher{Client: c, Types: artifactResolver(c), Namespace: "default",
		Validators: map[string]tools.ArtifactValidator{"implementation-plan": v}}).Tool())
	srv := &mcp.Server{Verifier: issuer, Surface: surface}
	publish := func(content string) map[string]any {
		got, _ := callTool(t, srv, issuer, "run-1", "publish_artifact", publishPlan("implementation-plan", content))
		return got
	}
	d4 := map[string]any{"id": "D4", "question": "Rollout?", "choice": "other", "note": "use the migration job", "appliedIn": "spec AC4"}
	for name, c := range map[string]struct {
		content, want string
	}{
		"re-opened": {planJSON([]map[string]any{decision("D4", false)}, []map[string]any{d4}), "D4 is already decided (other: use the migration job)"},
		"paraphrased": {planJSON([]map[string]any{}, []map[string]any{{"id": "D4", "question": "Rollout?", "choice": "b", "appliedIn": "x"}}),
			`resolved D4 must record the human's choice verbatim`},
		"invented": {planJSON([]map[string]any{}, []map[string]any{d4, {"id": "D9", "question": "q", "choice": "a", "appliedIn": "x"}}), "resolved D9 is not a human decision"},
		"dropped":  {planJSON([]map[string]any{decision("D5", true)}, []map[string]any{}), "D4 is decided (other: use the migration job) but missing from `resolved`"},
	} {
		got := publish(c.content)
		if got["accepted"] != false || !strings.Contains(toJSON(got), c.want) {
			t.Errorf("%s: %s", name, toJSON(got))
		}
	}
	if got := publish(planJSON([]map[string]any{decision("D5", true)}, []map[string]any{d4})); got["accepted"] != true {
		t.Fatalf("compliant plan = %s", toJSON(got))
	}
}
