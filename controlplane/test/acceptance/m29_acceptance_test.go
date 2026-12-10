// Acceptance tests for M29 — select to give feedback or ask (ADR-0140).
// Registry: acceptance/criteria.yaml (ADR-0100).
package acceptance

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/decide"
	"github.com/ron96g/beltwise/controlplane/internal/feedback"
	"github.com/ron96g/beltwise/controlplane/internal/restart"
	"github.com/ron96g/beltwise/controlplane/internal/tokens"
	"github.com/ron96g/beltwise/controlplane/internal/transcript"
	"github.com/ron96g/beltwise/controlplane/internal/ui"
)

func feedbackHandler(c client.Client, fb ui.FeedbackSubmitter) *ui.Handler {
	gates := &decide.Gates{Client: c}
	return &ui.Handler{Client: c, Recorder: transcript.NewMemory(), Namespace: "default", Decider: gates, Answerer: gates,
		Restart: &restart.Requester{Client: c}, Feedback: fb, Tokens: tokens.NewIssuer()}
}

func listFeedback(t *testing.T, c client.Client) []factoryv1.Feedback {
	t.Helper()
	var list factoryv1.FeedbackList
	if err := c.List(context.Background(), &list, client.InNamespace("default")); err != nil {
		t.Fatal(err)
	}
	return list.Items
}

func artifactOfStep(t *testing.T, c client.Client, typ string) factoryv1.Artifact {
	t.Helper()
	for _, a := range listArtifacts(t, c) {
		if a.Spec.ArtifactTypeRef.Name == typ && !factoryv1.IsSuperseded(a.Labels) {
			return a
		}
	}
	t.Fatalf("no live %s artifact", typ)
	return factoryv1.Artifact{}
}

func postDraft(t *testing.T, base, item, artifact, quote, comment string) (int, ui.FeedbackSummary) {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"artifact": artifact, "quote": quote, "comment": comment, "draft": true})
	code, out := uiPostJSON(t, base, "/api/v1/workitems/"+item+"/feedback", string(body))
	var fb ui.FeedbackSummary
	_ = json.Unmarshal(out, &fb)
	return code, fb
}

// AC-M29-1: a selected passage becomes a draft note (the console principal as author, the producing run/stage/step
// recorded); a draft can be edited and deleted; a submitted note cannot (409); a note on superseded output is refused.
func TestAC_M29_1_DraftNotes(t *testing.T) {
	rig := newStepRig(t)
	rig.drive(atVerdict)
	base := uiServer(t, feedbackHandler(rig.c, nil))
	notes := artifactOfStep(t, rig.c, "research-notes")

	code, draft := postDraft(t, base, "item-s", notes.Name, "# Notes", "Cite the cache file.")
	if code != http.StatusCreated || draft.Submitted || draft.State != "draft" || draft.Author != ui.ConsolePrincipal ||
		draft.Stage != "analyze" || draft.Step != "research" {
		t.Fatalf("draft = %d %+v", code, draft)
	}
	if code, out := uiPostJSON(t, base, "/api/v1/feedback/"+draft.Name+"/edit", `{"comment":"Cite cache.go."}`); code != http.StatusOK || !strings.Contains(string(out), "Cite cache.go.") {
		t.Fatalf("edit = %d %s", code, out)
	}
	if code, _ := uiPostJSON(t, base, "/api/v1/feedback/"+draft.Name+"/edit", `{"comment":" "}`); code != http.StatusBadRequest {
		t.Fatalf("empty edit = %d", code)
	}
	_, second := postDraft(t, base, "item-s", notes.Name, "Notes", "Second note.")
	if code, _ := uiPostJSON(t, base, "/api/v1/feedback/"+second.Name+"/delete", `{}`); code != http.StatusOK {
		t.Fatalf("delete = %d", code)
	}
	if n := len(listFeedback(t, rig.c)); n != 1 {
		t.Fatalf("notes after delete = %d, want 1", n)
	}
	// A submitted note is a record.
	fb := listFeedback(t, rig.c)[0]
	fb.Spec.Submitted = true
	if err := rig.c.Update(context.Background(), &fb); err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"edit", "delete"} {
		if code, _ := uiPostJSON(t, base, "/api/v1/feedback/"+fb.Name+"/"+action, `{"comment":"x"}`); code != http.StatusConflict {
			t.Fatalf("%s submitted = %d, want 409", action, code)
		}
	}
	if code, _ := uiGet(t, base, "/api/v1/feedback/"+fb.Name+"/edit"); code != http.StatusMethodNotAllowed {
		t.Fatalf("GET edit = %d, want 405", code)
	}
	// Output a restart superseded takes no notes.
	notes.Labels = map[string]string{factoryv1.RestartSupersededLabel: "r1"}
	if err := rig.c.Update(context.Background(), &notes); err != nil {
		t.Fatal(err)
	}
	if code, _ := postDraft(t, base, "item-s", notes.Name, "x", "on old output"); code != http.StatusConflict {
		t.Fatalf("draft on superseded output = %d, want 409", code)
	}
}

// AC-M29-2: at a human gate whose reject route goes back to the earliest producing stage, submitting the drafts marks
// them submitted with one batch id and rejects the gate through the decider (reason "Changes requested through N
// inline feedback note(s)" with the notes); the detail previews this before the click; a FeedbackSubmitted event is
// recorded.
func TestAC_M29_2_SubmitRejectsTheGate(t *testing.T) {
	rig, drive := newGateRig(t)
	drive(atGate)
	report := &factoryv1.Artifact{
		ObjectMeta: metav1.ObjectMeta{Name: "pr-883-report", Namespace: "default"},
		Spec: factoryv1.ArtifactSpec{WorkItemRef: factoryv1.LocalRef{Name: "pr-883"}, Stage: "analyze",
			ArtifactTypeRef: factoryv1.LocalRef{Name: "pr-review-report"}, Content: "The listener edge is fine.",
			ProducedBy: &factoryv1.LocalRef{Name: "pr-883-analyze-review-change-r1"}},
	}
	if err := rig.c.Create(context.Background(), report); err != nil {
		t.Fatal(err)
	}
	events := record.NewFakeRecorder(5)
	gates := &decide.Gates{Client: rig.c}
	sub := &feedback.Submitter{Client: rig.c, Decider: gates, Restarter: &restart.Requester{Client: rig.c}, Events: events}
	base := uiServer(t, feedbackHandler(rig.c, sub))
	if code, _ := postDraft(t, base, "pr-883", report.Name, "listener edge is fine", "It is not: the consumer edge is missing."); code != http.StatusCreated {
		t.Fatalf("draft = %d", code)
	}
	_, body := uiGet(t, base, "/api/v1/workitems/pr-883")
	var d ui.ItemDetail
	_ = json.Unmarshal(body, &d)
	if d.FeedbackPlan == nil || d.FeedbackPlan.Action != "reject" || d.FeedbackPlan.Gate != "review-verdict" ||
		d.FeedbackPlan.Summary != "Submit will reject gate review-verdict and send the item back to analyze." {
		t.Fatalf("plan = %+v", d.FeedbackPlan)
	}
	if code, out := uiPostJSON(t, base, "/api/v1/workitems/pr-883/feedback/submit", `{}`); code != http.StatusOK {
		t.Fatalf("submit = %d %s", code, out)
	}
	fb := listFeedback(t, rig.c)[0]
	if !fb.Spec.Submitted || fb.Spec.Batch == "" || fb.Spec.SubmittedBy != ui.ConsolePrincipal {
		t.Fatalf("note = %+v", fb.Spec)
	}
	var a factoryv1.Approval
	for _, x := range listApprovals(t, rig.c) {
		if x.Spec.Stage == "review-verdict" {
			a = x
		}
	}
	if a.Spec.Decision != "reject" || !strings.Contains(a.Spec.Comment, "Changes requested through 1 inline feedback note") ||
		!strings.Contains(a.Spec.Comment, "consumer edge is missing") {
		t.Fatalf("approval = %+v", a.Spec)
	}
	if ev := <-events.Events; !strings.Contains(ev, "FeedbackSubmitted") {
		t.Fatalf("event = %q", ev)
	}
	if code, _ := uiPostJSON(t, base, "/api/v1/workitems/pr-883/feedback/submit", `{}`); code != http.StatusBadRequest {
		t.Fatalf("submit with no drafts = %d, want 400", code)
	}
}

// AC-M29-3: without such a gate, submitting restarts from the earliest producing stage at the earliest step the notes
// target (M27); the next run of that step receives the note once (quote, comment and the version read), records it,
// and a later run of the step does not receive it again.
func TestAC_M29_3_SubmitRestartsAndDeliversOnce(t *testing.T) {
	rig := newStepRig(t)
	rig.drive(atVerdict)
	sub := &feedback.Submitter{Client: rig.c, Decider: &decide.Gates{Client: rig.c}, Restarter: &restart.Requester{Client: rig.c}}
	base := uiServer(t, feedbackHandler(rig.c, sub))
	explanation := artifactOfStep(t, rig.c, "pr-explanation")
	if code, _ := postDraft(t, base, "item-s", explanation.Name, "# Explanation", "Explain the watch, not only the cache."); code != http.StatusCreated {
		t.Fatalf("draft = %d", code)
	}
	if code, out := uiPostJSON(t, base, "/api/v1/workitems/item-s/feedback/submit", `{}`); code != http.StatusOK ||
		!strings.Contains(string(out), "Submit will restart stage analyze at step explain.") {
		t.Fatalf("submit = %d %s", code, out)
	}
	if r := getItem(t, rig.c, "item-s").Spec.Restart; r == nil || r.Stage != "analyze" || r.Step != "explain" {
		t.Fatalf("restart = %+v", r)
	}
	rig.drive(func(i *factoryv1.WorkItem) bool { return atVerdict(i) && i.Status.Round > 3 })
	note := listFeedback(t, rig.c)[0]
	var explain factoryv1.AgentRun
	for _, r := range stepRuns(t, rig.c, "explain") {
		if !factoryv1.IsSuperseded(r.Labels) {
			explain = r
		}
	}
	if len(explain.Status.Feedback) != 1 || explain.Status.Feedback[0] != note.Name {
		t.Fatalf("explain run recorded feedback %v, want [%s]", explain.Status.Feedback, note.Name)
	}
	spec, _ := rig.dp.Spec("default", "item-s", explain.Name)
	delivered := false
	for _, in := range spec.Inputs {
		if in.Type == "feedback" && strings.Contains(in.Content, "Explain the watch") && strings.Contains(in.Content, "> # Explanation") &&
			strings.Contains(in.Content, "The version the human read") {
			delivered = true
		}
	}
	if !delivered {
		t.Fatalf("the note was not delivered: %+v", spec.Inputs)
	}
	// Addressed: a later visit that keeps the explain run (a restart at the review step) delivers it to no run again.
	requestStepRestart(t, rig.c, "review-again", "analyze", "review")
	rig.drive(func(i *factoryv1.WorkItem) bool { return atVerdict(i) && i.Status.RestartHandled == "review-again" })
	for _, r := range listAgentRuns(t, rig.c) {
		if r.Name != explain.Name && len(r.Status.Feedback) != 0 {
			t.Fatalf("the addressed note was delivered again (to %s)", r.Name)
		}
	}
	_, body := uiGet(t, base, "/api/v1/workitems/item-s")
	var d ui.ItemDetail
	_ = json.Unmarshal(body, &d)
	if d.Feedback[0].State != "addressed" {
		t.Fatalf("note state = %q, want addressed", d.Feedback[0].State)
	}
	// A restart that supersedes the run that received it gives the note to the next run of the step again (its
	// output is gone, ADR-0140 §3).
	requestStepRestart(t, rig.c, "explain-again", "analyze", "explain")
	rig.drive(func(i *factoryv1.WorkItem) bool { return atVerdict(i) && i.Status.RestartHandled == "explain-again" })
	again := 0
	for _, r := range stepRuns(t, rig.c, "explain") {
		if !factoryv1.IsSuperseded(r.Labels) && len(r.Status.Feedback) == 1 {
			again++
		}
	}
	if again != 1 {
		t.Fatalf("live explain runs with the note = %d, want 1 (re-delivered after its receiver was superseded)", again)
	}
}

// failingDecider makes the gate action fail, as when the gate was decided meanwhile.
type failingDecider struct{}

func (failingDecider) Decide(context.Context, string, string, ui.Decision) error {
	return errors.New("decided meanwhile: conflict")
}

// AC-M29-4: when the reject (or restart) fails, the batch is unmarked: the notes are drafts again.
func TestAC_M29_4_FailedSubmitUnmarksTheBatch(t *testing.T) {
	rig, drive := newGateRig(t)
	drive(atGate)
	report := &factoryv1.Artifact{
		ObjectMeta: metav1.ObjectMeta{Name: "pr-883-report", Namespace: "default"},
		Spec: factoryv1.ArtifactSpec{WorkItemRef: factoryv1.LocalRef{Name: "pr-883"}, Stage: "analyze",
			ArtifactTypeRef: factoryv1.LocalRef{Name: "pr-review-report"}, Content: "x",
			ProducedBy: &factoryv1.LocalRef{Name: "pr-883-analyze-review-change-r1"}},
	}
	if err := rig.c.Create(context.Background(), report); err != nil {
		t.Fatal(err)
	}
	sub := &feedback.Submitter{Client: rig.c, Decider: failingDecider{}, Restarter: &restart.Requester{Client: rig.c}}
	base := uiServer(t, feedbackHandler(rig.c, sub))
	postDraft(t, base, "pr-883", report.Name, "x", "a note")
	if code, _ := uiPostJSON(t, base, "/api/v1/workitems/pr-883/feedback/submit", `{}`); code == http.StatusOK {
		t.Fatalf("a failing reject was reported as submitted")
	}
	var fb factoryv1.Feedback
	if err := rig.c.Get(context.Background(), types.NamespacedName{Namespace: "default", Name: listFeedback(t, rig.c)[0].Name}, &fb); err != nil {
		t.Fatal(err)
	}
	if fb.Spec.Submitted || fb.Spec.Batch != "" {
		t.Fatalf("the batch was not unmarked: %+v", fb.Spec)
	}
}

// AC-M29-5: an ask about a selected passage names the producing run (ADR-0144: an Explanation, not an ask run): it is
// recorded under that run with the quote, listed in the item detail, and a run outside the item is refused.
func TestAC_M29_5_AskAboutARun(t *testing.T) {
	rig := newStepRig(t)
	rig.drive(atVerdict)
	base := uiServer(t, feedbackHandler(rig.c, nil))
	research := stepRuns(t, rig.c, "research")[0]
	body, _ := json.Marshal(map[string]string{"workItem": "item-s", "run": research.Name, "via": "popover",
		"quote": "The manager caches every namespace.", "question": "Why every namespace?"})
	if code, out := uiPostJSON(t, base, "/api/v1/explanations", string(body)); code != http.StatusOK {
		t.Fatalf("ask = %d %s", code, out)
	}
	bad, _ := json.Marshal(map[string]string{"workItem": "item-s", "run": "other-run", "question": "q", "via": "popover"})
	if code, _ := uiPostJSON(t, base, "/api/v1/explanations", string(bad)); code != http.StatusBadRequest {
		t.Fatalf("ask about a foreign run = %d, want 400", code)
	}
	_, detail := uiGet(t, base, "/api/v1/workitems/item-s")
	var d ui.ItemDetail
	_ = json.Unmarshal(detail, &d)
	if len(d.Explanations) != 1 || d.Explanations[0].Run != research.Name || d.Explanations[0].Quote == "" {
		t.Fatalf("the ask is not listed under the run: %+v", d.Explanations)
	}
}
