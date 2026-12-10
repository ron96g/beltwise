// Acceptance tests for M33 — ask an agent (explain), ADR-0144. Registry: acceptance/criteria.yaml (ADR-0100).
package acceptance

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/ui"
)

// AC-M33-1: the Explanation kind is validated by its schema: a question is required and `via` is popover|rivet.
func TestAC_M33_1_ExplanationKindIsValidated(t *testing.T) {
	c := definitionClient(t)
	ctx := context.Background()
	mk := func(name, question, via string) error {
		return c.Create(ctx, &factoryv1.Explanation{ObjectMeta: metav1.ObjectMeta{Name: "m33-" + name, Namespace: "default"},
			Spec: factoryv1.ExplanationSpec{WorkItemRef: factoryv1.LocalRef{Name: "item-s"}, RunRef: factoryv1.LocalRef{Name: "r"},
				AgentRef: factoryv1.LocalRef{Name: "a"}, Question: question, Via: via}})
	}
	if err := mk("ok-1", "why?", "popover"); err != nil {
		t.Fatalf("valid explanation refused: %v", err)
	}
	if err := mk("bad-1", "", "popover"); err == nil {
		t.Fatal("an empty question was accepted")
	}
	if err := mk("bad-2", "why?", "mail"); err == nil {
		t.Fatal("an unknown via was accepted")
	}
}

// AC-M33-2: `POST /api/v1/explanations` records an Answering Explanation owned by the item for one of the item's runs,
// returns the producing agent, its tier, a scoped token and the thread; 404 unknown item, 400 foreign run / bad thread /
// missing question, 405 non-POST — and no AgentRun is created.
func TestAC_M33_2_CreateExplanation(t *testing.T) {
	rig := newStepRig(t)
	rig.drive(atVerdict)
	base := uiServer(t, feedbackHandler(rig.c, nil))
	runsBefore := len(listAgentRuns(t, rig.c))
	research := stepRuns(t, rig.c, "research")[0]
	post := func(m map[string]string) (int, []byte) {
		b, _ := json.Marshal(m)
		return uiPostJSON(t, base, "/api/v1/explanations", string(b))
	}
	code, out := post(map[string]string{"workItem": "item-s", "run": research.Name, "question": "Why?", "quote": "q", "via": "popover"})
	if code != http.StatusOK {
		t.Fatalf("create = %d %s", code, out)
	}
	var s ui.ExplainSession
	_ = json.Unmarshal(out, &s)
	if s.Name == "" || s.Agent != research.Spec.AgentRef.Name || s.Token == "" || s.Model == "" {
		t.Fatalf("session = %+v", s)
	}
	var ex factoryv1.Explanation
	if err := rig.c.Get(context.Background(), client.ObjectKey{Namespace: "default", Name: s.Name}, &ex); err != nil {
		t.Fatal(err)
	}
	if ex.Status.Phase != factoryv1.ExplanationAnswering || len(ex.OwnerReferences) != 1 || ex.OwnerReferences[0].Name != "item-s" ||
		ex.Spec.AskedBy != ui.ConsolePrincipal {
		t.Fatalf("explanation = %+v %+v", ex.Spec, ex.Status)
	}
	// A follow-up carries the thread.
	code, out = post(map[string]string{"workItem": "item-s", "run": research.Name, "question": "And then?", "via": "rivet", "thread": s.Name})
	var follow ui.ExplainSession
	_ = json.Unmarshal(out, &follow)
	if code != http.StatusOK || len(follow.Thread) != 1 || follow.Thread[0].Question != "Why?" {
		t.Fatalf("follow-up = %d %+v", code, follow)
	}
	for name, c := range map[string]struct {
		body map[string]string
		want int
	}{
		"unknown item": {map[string]string{"workItem": "nope", "run": research.Name, "question": "q", "via": "popover"}, 404},
		"foreign run":  {map[string]string{"workItem": "item-s", "run": "other", "question": "q", "via": "popover"}, 400},
		"no question":  {map[string]string{"workItem": "item-s", "run": research.Name, "via": "popover"}, 400},
		"bad thread":   {map[string]string{"workItem": "item-s", "run": research.Name, "question": "q", "via": "popover", "thread": "x"}, 400},
		"bad via":      {map[string]string{"workItem": "item-s", "run": research.Name, "question": "q", "via": "x"}, 400},
	} {
		if code, _ := post(c.body); code != c.want {
			t.Errorf("%s = %d, want %d", name, code, c.want)
		}
	}
	if code, _ := uiGet(t, base, "/api/v1/explanations"); code != http.StatusMethodNotAllowed {
		t.Errorf("GET explanations = %d, want 405", code)
	}
	if got := len(listAgentRuns(t, rig.c)); got != runsBefore {
		t.Fatalf("an explanation created an AgentRun (%d → %d)", runsBefore, got)
	}
}

// AC-M33-3: the answer is recorded once: `POST /api/v1/explanations/{name}/answer` sets Answered with the answer and
// model, a second answer is 409, an unknown explanation 404, a non-POST 405; the item detail lists it under the run.
func TestAC_M33_3_AnswerOnce(t *testing.T) {
	rig := newStepRig(t)
	rig.drive(atVerdict)
	base := uiServer(t, feedbackHandler(rig.c, nil))
	research := stepRuns(t, rig.c, "research")[0]
	b, _ := json.Marshal(map[string]string{"workItem": "item-s", "run": research.Name, "question": "Why?", "via": "popover"})
	_, out := uiPostJSON(t, base, "/api/v1/explanations", string(b))
	var s ui.ExplainSession
	_ = json.Unmarshal(out, &s)
	path := "/api/v1/explanations/" + s.Name + "/answer"
	if code, out := uiPostJSON(t, base, path, `{"answer":"Because the manager watches all.","model":"tier:fast"}`); code != http.StatusOK {
		t.Fatalf("answer = %d %s", code, out)
	}
	if code, _ := uiPostJSON(t, base, path, `{"answer":"again"}`); code != http.StatusConflict {
		t.Fatalf("second answer = %d, want 409", code)
	}
	if code, _ := uiPostJSON(t, base, "/api/v1/explanations/nope/answer", `{"answer":"x"}`); code != http.StatusNotFound {
		t.Fatalf("unknown = %d, want 404", code)
	}
	if code, _ := uiGet(t, base, path); code != http.StatusMethodNotAllowed {
		t.Fatalf("GET answer = %d, want 405", code)
	}
	_, detail := uiGet(t, base, "/api/v1/workitems/item-s")
	var d ui.ItemDetail
	_ = json.Unmarshal(detail, &d)
	if len(d.Explanations) != 1 || d.Explanations[0].Phase != "Answered" || d.Explanations[0].Answer != "Because the manager watches all." ||
		d.Explanations[0].AnsweredAt == "" {
		t.Fatalf("explanations = %+v", d.Explanations)
	}
}

// AC-M33-4: an artifact a pre-ADR-0144 ask run published is labelled superseded (kept, not deleted), so it no longer
// counts as the item's output; the ask-run route is gone (404/405).
func TestAC_M33_4_AskRunOutputsAreSuperseded(t *testing.T) {
	rig := newStepRig(t)
	rig.drive(atVerdict)
	ctx := context.Background()
	ask := &factoryv1.AgentRun{ObjectMeta: metav1.ObjectMeta{Name: "item-s-chat-ask-0000beef", Namespace: "default",
		Labels: map[string]string{"factory.ai-dlc.io/chat-ask": "true"}},
		Spec: factoryv1.AgentRunSpec{WorkItemRef: factoryv1.LocalRef{Name: "item-s"}, AgentRef: factoryv1.LocalRef{Name: "architect"}, Stage: "chat", Step: "ask", Task: "q"}}
	if err := rig.c.Create(ctx, ask); err != nil {
		t.Fatal(err)
	}
	stray := &factoryv1.Artifact{ObjectMeta: metav1.ObjectMeta{Name: "item-s-stray-adr", Namespace: "default"},
		Spec: factoryv1.ArtifactSpec{WorkItemRef: factoryv1.LocalRef{Name: "item-s"}, Stage: "chat", ArtifactTypeRef: factoryv1.LocalRef{Name: "adr"},
			ProducedBy: &factoryv1.LocalRef{Name: ask.Name}, Content: "# ADR"}}
	if err := rig.c.Create(ctx, stray); err != nil {
		t.Fatal(err)
	}
	reconcileItem(t, rig.wi, "item-s")
	var got factoryv1.Artifact
	if err := rig.c.Get(ctx, client.ObjectKey{Namespace: "default", Name: stray.Name}, &got); err != nil {
		t.Fatalf("the stray artifact was deleted: %v", err)
	}
	if got.Labels[factoryv1.ArtifactSupersededLabel] != "true" {
		t.Fatalf("labels = %v", got.Labels)
	}
	base := uiServer(t, feedbackHandler(rig.c, nil))
	if code, _ := uiPostJSON(t, base, "/api/v1/chat/asks", `{}`); code == http.StatusOK {
		t.Fatal("the ask-run route still answers")
	}
}
