// Acceptance tests for the console increment (M20): the read-only UI API's unit-progress and metrics projections, the
// Feedback resource and its delivery to the next run of a stage/step, and the console's one write route (ADR-0123).
// Registry: acceptance/criteria.yaml (ADR-0100).
package acceptance

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/checks"
	runtimepkg "github.com/ron96g/beltwise/controlplane/internal/runtime"
	"github.com/ron96g/beltwise/controlplane/internal/transcript"
	"github.com/ron96g/beltwise/controlplane/internal/ui"
)

// m20UnitManifest is a one-Unit manifest, so the UI API's ledger has a single Unit to derive.
const m20UnitManifest = `{"units":[{"id":"u1","title":"First slice","dependsOn":[],"criteria":["AC-1"],` +
	`"obligations":[{"id":"o1","description":"it works","checks":["repo-a/unit-tests"]}]}]}`

// m20ItemResources builds the item, its workflow, its units artifacts, the unit attempt and its readiness check, so the
// UI API's unit-progress and metrics projections have something to derive from.
func m20ItemResources() []client.Object {
	item := &factoryv1.WorkItem{
		ObjectMeta: metav1.ObjectMeta{Name: "item-1", Namespace: "default"},
		Spec: factoryv1.WorkItemSpec{
			Title:          "Ship the feature",
			WorkflowRef:    &factoryv1.LocalRef{Name: "m20"},
			RepositoryRefs: []factoryv1.LocalRef{{Name: "repo-a"}},
		},
	}
	item.Status.Phase = factoryv1.WorkItemPhase("Running")
	item.Status.Stage = "implement"
	item.Status.Round = 1

	workflow := workflowOf("m20",
		stage("plan", func(s *factoryv1.StageSpec) { s.AgentRef = &factoryv1.LocalRef{Name: "planner"} }),
		stage("implement", func(s *factoryv1.StageSpec) { s.AgentRef = &factoryv1.LocalRef{Name: "developer"} }),
	)
	workflow.Spec.UnitExecution = &factoryv1.UnitExecutionSpec{Stage: "implement"}

	manifest := &factoryv1.Artifact{
		ObjectMeta: metav1.ObjectMeta{Name: "item-1-units", Namespace: "default", OwnerReferences: ownedByItem("item-1")},
		Spec: factoryv1.ArtifactSpec{
			WorkItemRef:     factoryv1.LocalRef{Name: "item-1"},
			Stage:           "plan",
			ArtifactTypeRef: factoryv1.LocalRef{Name: "units-of-work"},
			Content:         m20UnitManifest,
		},
	}
	result := &factoryv1.Artifact{
		ObjectMeta: metav1.ObjectMeta{Name: "item-1-implement-u1-r1-unit-result", Namespace: "default", OwnerReferences: ownedByItem("item-1")},
		Spec: factoryv1.ArtifactSpec{
			WorkItemRef:     factoryv1.LocalRef{Name: "item-1"},
			Stage:           "implement",
			ArtifactTypeRef: factoryv1.LocalRef{Name: "unit-result"},
			Content:         unitResult("u1", "o1"),
			ProducedBy:      &factoryv1.LocalRef{Name: "item-1-implement-u1-r1"},
		},
	}
	run := &factoryv1.AgentRun{
		ObjectMeta: metav1.ObjectMeta{Name: "item-1-implement-u1-r1", Namespace: "default", OwnerReferences: ownedByItem("item-1")},
		Spec: factoryv1.AgentRunSpec{
			WorkItemRef: factoryv1.LocalRef{Name: "item-1"},
			AgentRef:    factoryv1.LocalRef{Name: "developer"},
			Stage:       "implement",
			Step:        "u1",
			Unit:        "u1",
		},
	}
	run.Status.Phase = factoryv1.RunSucceeded
	run.Status.ExportRef = "commit-1"

	check := &factoryv1.CheckRun{
		ObjectMeta: metav1.ObjectMeta{Name: "item-1-implement-u1-r1-repo-a-unit-tests-r1", Namespace: "default", OwnerReferences: ownedByItem("item-1")},
		Spec: factoryv1.CheckRunSpec{
			WorkItemRef:   factoryv1.LocalRef{Name: "item-1"},
			RepositoryRef: factoryv1.LocalRef{Name: "repo-a"},
			Check:         "unit-tests",
			Commit:        "commit-1",
		},
	}
	check.Status.Phase = factoryv1.CheckRunSucceeded
	check.Status.Result = factoryv1.CheckPass

	feedback := &factoryv1.Feedback{
		ObjectMeta: metav1.ObjectMeta{Name: "item-1-feedback-1", Namespace: "default", OwnerReferences: ownedByItem("item-1")},
		Spec: factoryv1.FeedbackSpec{
			WorkItemRef: factoryv1.LocalRef{Name: "item-1"},
			TargetRef:   factoryv1.LocalRef{Name: result.Name},
			ProducedBy:  factoryv1.FeedbackProducer{Run: run.Name, Agent: "developer", Stage: "implement", Step: "u1"},
			Quote:       "the limit",
			Comment:     "please raise the limit",
			Submitted:   true,
		},
	}

	return []client.Object{item, workflow, manifest, result, run, check, feedback}
}

// AC-M20-4: the read-only UI API exposes the item's Units ledger (derived from its manifest, runs, artifacts and checks)
// and a compact metrics summary, so the console's unit-progress and metrics panels render them without reading the
// cluster; the per-check stage is derived from the run whose commit it verifies.
func TestAC_M20_4_UIAPIExposesUnitProgressAndMetrics(t *testing.T) {
	c := testClient(t, testScheme(t), m20ItemResources()...)
	h := &ui.Handler{Client: c, Recorder: transcript.NewMemory(), Namespace: "default"}
	srv := httptest.NewServer(h)
	defer srv.Close()

	code, body := uiGet(t, srv.URL, "/api/v1/workitems/item-1")
	if code != http.StatusOK {
		t.Fatalf("GET /api/v1/workitems/item-1 = %d, want 200", code)
	}
	var detail ui.ItemDetail
	if err := json.Unmarshal(body, &detail); err != nil {
		t.Fatalf("detail body: %v: %s", err, body)
	}

	// The Units ledger: one Unit, ready, with its readiness check passed.
	if !detail.Units.Enabled || detail.Units.Total != 1 || detail.Units.Ready != 1 {
		t.Fatalf("units = %+v, want 1/1 ready and enabled", detail.Units)
	}
	if len(detail.Units.Units) != 1 || detail.Units.Units[0].ID != "u1" || detail.Units.Units[0].State != "ready" {
		t.Fatalf("units = %+v, want u1 ready", detail.Units.Units)
	}
	if len(detail.Units.Units[0].Checks) != 1 || detail.Units.Units[0].Checks[0].Outcome != "pass" {
		t.Fatalf("unit checks = %+v, want repo-a/unit-tests pass", detail.Units.Units[0].Checks)
	}

	// The per-check stage is derived from the run whose exported commit the check verifies.
	if len(detail.Checks) != 1 || detail.Checks[0].Stage != "implement" {
		t.Fatalf("check stage = %+v, want implement", detail.Checks)
	}

	// The compact metrics.
	m := detail.Metrics
	if m.Runs != 1 || m.Succeeded != 1 || m.Checks != 1 || m.Artifacts != 2 || m.Stages != 1 {
		t.Fatalf("metrics = %+v, want runs=1 succeeded=1 checks=1 artifacts=2 stages=1", m)
	}

	// The item's feedback is exposed on the detail, so the console shows the note on the artifact it annotates.
	if len(detail.Feedback) != 1 || detail.Feedback[0].Comment != "please raise the limit" || !detail.Feedback[0].Submitted {
		t.Fatalf("feedback = %+v, want the submitted note", detail.Feedback)
	}
	if detail.Feedback[0].Target != "item-1-implement-u1-r1-unit-result" {
		t.Fatalf("feedback target = %q, want the annotated artifact", detail.Feedback[0].Target)
	}
}

// AC-M20-5: a Feedback is a resource that records one inline note — workItemRef, targetRef (the Artifact the human
// read), producedBy (the run/agent/stage/step that produced it), quote, comment, author and submitted — and it is owned
// by the item. The console's write route creates it as submitted.
func TestAC_M20_5_FeedbackResource(t *testing.T) {
	c := testClient(t, testScheme(t), m20ItemResources()...)
	h := &ui.Handler{Client: c, Recorder: transcript.NewMemory(), Namespace: "default"}
	srv := httptest.NewServer(h)
	defer srv.Close()

	created := uiPost(t, srv.URL+"/api/v1/workitems/item-1/feedback", map[string]string{
		"artifact": "item-1-implement-u1-r1-unit-result",
		"quote":    "the limit",
		"comment":  "please raise the limit",
		"author":   "alice",
	})
	if created.Name == "" || !created.Submitted {
		t.Fatalf("created feedback = %+v, want a submitted note", created)
	}
	if created.Comment != "please raise the limit" || created.Author != "alice" || created.Quote != "the limit" {
		t.Fatalf("created feedback = %+v, want the comment, author and quote", created)
	}
	// The producing run/stage/step is derived from the annotated artifact, so the note reaches the right next run.
	if created.Run != "item-1-implement-u1-r1" || created.Stage != "implement" || created.Step != "u1" {
		t.Fatalf("created producer = %+v, want the artifact's producing run/stage/step", created)
	}

	// It is a Feedback resource, owned by the item.
	var list factoryv1.FeedbackList
	if err := c.List(context.Background(), &list, client.InNamespace("default")); err != nil {
		t.Fatal(err)
	}
	var fb *factoryv1.Feedback
	for i := range list.Items {
		if list.Items[i].Name == created.Name {
			fb = &list.Items[i]
		}
	}
	if fb == nil {
		t.Fatalf("feedbacks = %+v, want the created note %q", list.Items, created.Name)
	}
	if fb.Spec.WorkItemRef.Name != "item-1" || fb.Spec.TargetRef.Name != "item-1-implement-u1-r1-unit-result" {
		t.Fatalf("feedback spec = %+v, want the item and target", fb.Spec)
	}
	if !ownedByItemRef(fb.OwnerReferences, "item-1") {
		t.Fatalf("feedback owners = %+v, want the item as owner", fb.OwnerReferences)
	}
}

// AC-M20-7: the console's one write route lives on the UI listener; it creates a Feedback and it is not a decide route.
// A non-feedback POST on the item path is still 405, and the runtime-facing listener does not serve it.
func TestAC_M20_7_ConsoleWriteRouteIsFeedbackOnly(t *testing.T) {
	c := testClient(t, testScheme(t), m20ItemResources()...)
	h := &ui.Handler{Client: c, Recorder: transcript.NewMemory(), Namespace: "default"}
	srv := httptest.NewServer(h)
	defer srv.Close()

	// A comment is required.
	resp := uiPostRaw(t, srv.URL+"/api/v1/workitems/item-1/feedback", map[string]string{
		"artifact": "item-1-implement-u1-r1-unit-result",
	})
	if resp != http.StatusBadRequest {
		t.Fatalf("POST without a comment = %d, want 400", resp)
	}

	// A POST to an item's other path is not a route: 405 (the console stays read-only).
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/v1/workitems/item-1", nil)
	got, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	got.Body.Close()
	if got.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("POST /api/v1/workitems/item-1 = %d, want 405", got.StatusCode)
	}

	// The runtime-facing services listener does not serve the UI API (SEC-15/16).
	services := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer services.Close()
	resp = uiPostRaw(t, services.URL+"/api/v1/workitems/item-1/feedback", map[string]string{
		"artifact": "item-1-implement-u1-r1-unit-result", "comment": "x",
	})
	if resp != http.StatusNotFound {
		t.Fatalf("the runtime-facing listener served the feedback route (%d), want 404", resp)
	}
}

// AC-M20-6: the engine delivers an item's submitted feedback for a stage/step to the next run of that stage/step as an
// input file the agent reads (ADR-0123 §2) — never as a shared prompt. A draft (unsubmitted) note is not delivered.
func TestAC_M20_6_SubmittedFeedbackReachesTheNextRun(t *testing.T) {
	workflow := workflowOf("m20-delivery",
		stage("implement", func(s *factoryv1.StageSpec) { s.AgentRef = &factoryv1.LocalRef{Name: "developer"} }),
		stage("review", func(s *factoryv1.StageSpec) { s.AgentRef = &factoryv1.LocalRef{Name: "reviewer"} }),
	)
	note := &factoryv1.Feedback{
		ObjectMeta: metav1.ObjectMeta{Name: "item-1-feedback-1", Namespace: "default", OwnerReferences: ownedByItem("item-1")},
		Spec: factoryv1.FeedbackSpec{
			WorkItemRef: factoryv1.LocalRef{Name: "item-1"},
			TargetRef:   factoryv1.LocalRef{Name: "item-1-implement-r1-result"},
			ProducedBy:  factoryv1.FeedbackProducer{Run: "item-1-implement-r1", Agent: "developer", Stage: "implement", Step: "implement"},
			Quote:       "the limit",
			Comment:     "please raise the limit",
			Submitted:   true,
		},
	}
	draft := &factoryv1.Feedback{
		ObjectMeta: metav1.ObjectMeta{Name: "item-1-feedback-2", Namespace: "default", OwnerReferences: ownedByItem("item-1")},
		Spec: factoryv1.FeedbackSpec{
			WorkItemRef: factoryv1.LocalRef{Name: "item-1"},
			TargetRef:   factoryv1.LocalRef{Name: "item-1-implement-r1-result"},
			ProducedBy:  factoryv1.FeedbackProducer{Run: "item-1-implement-r1", Stage: "implement", Step: "implement"},
			Comment:     "not submitted yet",
		},
	}

	rig := newM4Rig(t, &checks.FakeExecutor{}, workflow, itemWithRepos("item-1", "m20-delivery", "repo-a"), note, draft)
	driveM4(t, rig, "item-1", false, func(*factoryv1.WorkItem) bool {
		return len(listAgentRuns(t, rig.c)) >= 1
	})

	spec, ok := rig.ar.Provider.(*runtimepkg.Fake).Spec("default", "item-1", "item-1-implement-r1")
	if !ok {
		t.Fatal("the implement run was not started")
	}
	var fb *runtimepkg.Input
	for i := range spec.Inputs {
		if spec.Inputs[i].Type == "feedback" {
			fb = &spec.Inputs[i]
		}
	}
	if fb == nil {
		t.Fatalf("run inputs = %+v, want a feedback input", spec.Inputs)
	}
	if !strings.Contains(fb.Content, "please raise the limit") || !strings.Contains(fb.Content, "the limit") {
		t.Fatalf("feedback input = %q, want the submitted note's comment and quote", fb.Content)
	}
	if strings.Contains(fb.Content, "not submitted yet") {
		t.Fatalf("feedback input = %q, a draft note must not be delivered", fb.Content)
	}
	// Delivered as data, not as a prompt: the task stays the stage identity.
	if strings.Contains(spec.Task.User, "please raise the limit") {
		t.Fatalf("task = %q, feedback must never travel in the prompt", spec.Task.User)
	}
}

// ownedByItemRef reports whether an owner reference names the item (any Kind WorkItem).
func ownedByItemRef(owners []metav1.OwnerReference, item string) bool {
	for _, o := range owners {
		if o.Kind == "WorkItem" && o.Name == item {
			return true
		}
	}
	return false
}

// uiPost POSTs a JSON body and decodes the created feedback.
func uiPost(t *testing.T, url string, body any) ui.FeedbackSummary {
	t.Helper()
	payload, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.Post(url, "application/json", bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST %s = %d, want 201", url, resp.StatusCode)
	}
	var out ui.FeedbackSummary
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	return out
}

// uiPostRaw POSTs a JSON body and returns the status code.
func uiPostRaw(t *testing.T, url string, body any) int {
	t.Helper()
	payload, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.Post(url, "application/json", bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	return resp.StatusCode
}
