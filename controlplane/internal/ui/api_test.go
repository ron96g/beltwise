package ui

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/artifacttype"
	"github.com/ron96g/beltwise/controlplane/internal/tokens"
	"github.com/ron96g/beltwise/controlplane/internal/transcript"
)

func testScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := factoryv1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	return scheme
}

func testClient(t *testing.T, objs ...client.Object) client.Client {
	t.Helper()
	return fake.NewClientBuilder().
		WithScheme(testScheme(t)).
		WithObjects(objs...).
		WithStatusSubresource(&factoryv1.WorkItem{}, &factoryv1.AgentRun{}, &factoryv1.CheckRun{}, &factoryv1.Workspace{}).
		Build()
}

func get(t *testing.T, h *Handler, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec
}

// AC-M14-3: the read-only UI API exposes an item's artifacts (non-superseded only), so the phase view shows the
// selected phase's main artifact from them.
func TestAC_M14_3_ItemDetailExposesArtifacts(t *testing.T) {
	item := &factoryv1.WorkItem{
		ObjectMeta: metav1.ObjectMeta{Name: "item-1", Namespace: "default"},
		Spec:       factoryv1.WorkItemSpec{Title: "Plan the work"},
	}
	current := &factoryv1.Artifact{
		ObjectMeta: metav1.ObjectMeta{
			Name:            "item-1-plan-r1-implementation-plan",
			Namespace:       "default",
			OwnerReferences: []metav1.OwnerReference{{APIVersion: factoryv1.GroupVersion.String(), Kind: "WorkItem", Name: "item-1"}},
		},
		Spec: factoryv1.ArtifactSpec{
			WorkItemRef:     factoryv1.LocalRef{Name: "item-1"},
			Stage:           "plan",
			ArtifactTypeRef: factoryv1.LocalRef{Name: "implementation-plan"},
			Content:         `{"risks":"Low","decisions":[]}`,
			ProducedBy:      &factoryv1.LocalRef{Name: "item-1-plan-r1"},
		},
	}
	superseded := &factoryv1.Artifact{
		ObjectMeta: metav1.ObjectMeta{
			Name:            "item-1-plan-r0-implementation-plan",
			Namespace:       "default",
			Labels:          map[string]string{factoryv1.ArtifactSupersededLabel: "true"},
			OwnerReferences: []metav1.OwnerReference{{APIVersion: factoryv1.GroupVersion.String(), Kind: "WorkItem", Name: "item-1"}},
		},
		Spec: factoryv1.ArtifactSpec{
			WorkItemRef:     factoryv1.LocalRef{Name: "item-1"},
			Stage:           "plan",
			ArtifactTypeRef: factoryv1.LocalRef{Name: "implementation-plan"},
			Content:         `{"risks":"old"}`,
		},
	}
	other := &factoryv1.Artifact{
		ObjectMeta: metav1.ObjectMeta{
			Name:            "item-2-plan-r1-implementation-plan",
			Namespace:       "default",
			OwnerReferences: []metav1.OwnerReference{{APIVersion: factoryv1.GroupVersion.String(), Kind: "WorkItem", Name: "item-2"}},
		},
		Spec: factoryv1.ArtifactSpec{
			WorkItemRef: factoryv1.LocalRef{Name: "item-2"},
			Stage:       "plan", ArtifactTypeRef: factoryv1.LocalRef{Name: "implementation-plan"}, Content: `{}`,
		},
	}
	// The ArtifactType the artifacts reference: its format is what the projection exposes (ADR-0113 §1).
	planType := &factoryv1.ArtifactType{
		ObjectMeta: metav1.ObjectMeta{Name: "implementation-plan", Namespace: "default"},
		Spec:       factoryv1.ArtifactTypeSpec{Format: "json"},
	}

	c := testClient(t, item, current, superseded, other, planType)
	h := &Handler{Client: c, Namespace: "default", ArtifactTypes: &artifacttype.K8sResolver{Client: c, Namespace: "default"}}
	rec := get(t, h, "/api/v1/workitems/item-1")
	if rec.Code != http.StatusOK {
		t.Fatalf("detail code = %d, want 200", rec.Code)
	}
	var got ItemDetail
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Artifacts) != 1 {
		t.Fatalf("artifacts = %+v, want the one non-superseded artifact of item-1", got.Artifacts)
	}
	a := got.Artifacts[0]
	if a.Name != current.Name || a.Stage != "plan" || a.Type != "implementation-plan" || a.Format != "json" {
		t.Fatalf("artifact = %+v", a)
	}
	if a.Content != current.Spec.Content {
		t.Fatalf("artifact content = %q", a.Content)
	}
	if a.ProducedBy == nil || a.ProducedBy.Name != "item-1-plan-r1" {
		t.Fatalf("artifact producedBy = %+v", a.ProducedBy)
	}
}

// AC-M14-3: an artifact whose ArtifactType cannot be resolved degrades gracefully — the detail still returns (no error)
// with an empty format for that artifact (Handler.artifactFormat).
func TestAC_M14_3_ArtifactFormatDegradesWhenTypeIsMissing(t *testing.T) {
	item := &factoryv1.WorkItem{
		ObjectMeta: metav1.ObjectMeta{Name: "item-1", Namespace: "default"},
		Spec:       factoryv1.WorkItemSpec{Title: "Plan the work"},
	}
	artifact := &factoryv1.Artifact{
		ObjectMeta: metav1.ObjectMeta{
			Name:            "item-1-plan-r1-missing-type",
			Namespace:       "default",
			OwnerReferences: []metav1.OwnerReference{{APIVersion: factoryv1.GroupVersion.String(), Kind: "WorkItem", Name: "item-1"}},
		},
		Spec: factoryv1.ArtifactSpec{
			WorkItemRef:     factoryv1.LocalRef{Name: "item-1"},
			Stage:           "plan",
			ArtifactTypeRef: factoryv1.LocalRef{Name: "not-a-defined-type"},
			Content:         "body",
		},
	}
	// No ArtifactType CR for the reference: the resolver cannot resolve it.
	c := testClient(t, item, artifact)
	h := &Handler{Client: c, Namespace: "default", ArtifactTypes: &artifacttype.K8sResolver{Client: c, Namespace: "default"}}

	rec := get(t, h, "/api/v1/workitems/item-1")
	if rec.Code != http.StatusOK {
		t.Fatalf("detail code = %d, want 200 (an unresolved type must not fail the detail)", rec.Code)
	}
	var got ItemDetail
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Artifacts) != 1 {
		t.Fatalf("artifacts = %+v, want the one artifact", got.Artifacts)
	}
	if got.Artifacts[0].Format != "" {
		t.Fatalf("format = %q, want empty (the ArtifactType is missing)", got.Artifacts[0].Format)
	}
}

func TestListAndDetail(t *testing.T) {
	item := &factoryv1.WorkItem{
		ObjectMeta: metav1.ObjectMeta{Name: "item-1", Namespace: "default"},
		Spec:       factoryv1.WorkItemSpec{Title: "Fix the bug", WorkflowRef: &factoryv1.LocalRef{Name: "factory-plan"}},
	}
	item.Status.Phase = "Running"
	item.Status.Stage = "implement"
	item.Status.LastCheck = &factoryv1.CheckSummary{Name: "unit-tests", Result: factoryv1.CheckPass, EvidenceRef: "item-1-verify-r1"}
	run := &factoryv1.AgentRun{
		ObjectMeta: metav1.ObjectMeta{Name: "item-1-implement-r1", Namespace: "default"},
		Spec:       factoryv1.AgentRunSpec{WorkItemRef: factoryv1.LocalRef{Name: "item-1"}, Stage: "implement", Step: "edit"},
	}
	run.Status.Phase = factoryv1.RunSucceeded

	h := &Handler{Client: testClient(t, item, run), Recorder: transcript.NewMemory(), Namespace: "default"}

	list := get(t, h, "/api/v1/workitems")
	if list.Code != http.StatusOK {
		t.Fatalf("list code = %d, want 200", list.Code)
	}
	var items []ItemSummary
	if err := json.Unmarshal(list.Body.Bytes(), &items); err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].Name != "item-1" || items[0].Title != "Fix the bug" || items[0].Stage != "implement" {
		t.Fatalf("items = %+v", items)
	}
	if items[0].LastCheck == nil || items[0].LastCheck.Result != factoryv1.CheckPass {
		t.Fatalf("lastCheck = %+v, want pass", items[0].LastCheck)
	}
	// The items list carries the item's workflow, so the console can show a Workflow column.
	if items[0].WorkflowRef == nil || items[0].WorkflowRef.Name != "factory-plan" {
		t.Fatalf("workflowRef = %+v, want factory-plan", items[0].WorkflowRef)
	}

	detail := get(t, h, "/api/v1/workitems/item-1")
	if detail.Code != http.StatusOK {
		t.Fatalf("detail code = %d, want 200", detail.Code)
	}
	var got ItemDetail
	if err := json.Unmarshal(detail.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Item.Name != "item-1" || len(got.Runs) != 1 || got.Runs[0].Name != "item-1-implement-r1" {
		t.Fatalf("detail = %+v", got)
	}
}

func TestNoWriteRoute(t *testing.T) {
	h := &Handler{Client: testClient(t), Namespace: "default"}

	// ADR-0130: POST /api/v1/workitems creates a new item (spec only); nothing can modify or delete an existing one.
	for _, m := range []string{http.MethodPut, http.MethodPatch, http.MethodDelete} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(m, "/api/v1/workitems/item-1", nil))
		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("%s item code = %d, want 405", m, rec.Code)
		}
	}

	if rec := get(t, h, "/api/v1/approve"); rec.Code != http.StatusNotFound {
		t.Fatalf("GET /api/v1/approve = %d, want 404", rec.Code)
	}
	if rec := get(t, h, "/api/v1/workitems/item-1/decide"); rec.Code != http.StatusNotFound {
		t.Fatalf("decide path = %d, want 404", rec.Code)
	}
}

func TestTranscriptKeepsObservedAndReportedApart(t *testing.T) {
	recorder := transcript.NewMemory()
	ctx := context.Background()
	if err := recorder.Observe(ctx, "run-1", "tool:read_file", `{"path":"a.go"}`); err != nil {
		t.Fatal(err)
	}
	if err := recorder.Report(ctx, "run-1", 1, "assistant", "thinking"); err != nil {
		t.Fatal(err)
	}

	run := &factoryv1.AgentRun{
		ObjectMeta: metav1.ObjectMeta{Name: "run-1", Namespace: "default"},
		Spec:       factoryv1.AgentRunSpec{WorkItemRef: factoryv1.LocalRef{Name: "item-1"}},
	}
	h := &Handler{Client: testClient(t, run), Recorder: recorder, Namespace: "default"}
	rec := get(t, h, "/api/v1/transcripts/run-1")
	if rec.Code != http.StatusOK {
		t.Fatalf("transcript code = %d, want 200", rec.Code)
	}
	var got Transcript
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Observed) != 1 || got.Observed[0].Role != "tool:read_file" {
		t.Fatalf("observed = %+v", got.Observed)
	}
	if len(got.Reported) != 1 || got.Reported[0].Content != "thinking" {
		t.Fatalf("reported = %+v", got.Reported)
	}
}

func TestChatSessionIssuesAScopedToken(t *testing.T) {
	issuer := tokens.NewIssuer()
	h := &Handler{
		Client:       testClient(t),
		Tokens:       issuer,
		ProxyBaseURL: "http://proxy.test",
		Namespace:    "default",
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/chat/sessions", strings.NewReader(`{"name":"chat-abc"}`))
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("chat session code = %d, want 200", rec.Code)
	}
	var got ChatSession
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Model != "tier:fast" || got.ProxyBaseURL != "http://proxy.test" || got.Token == "" {
		t.Fatalf("chat session = %+v", got)
	}
	// The token is scoped: it verifies and is bound to the chat name, so the proxy can attribute the calls.
	if name, ok := issuer.Verify(got.Token); !ok || name != "chat-abc" {
		t.Fatalf("verify = %q, %v; want chat-abc, true", name, ok)
	}

	// A session route is POST-only; a GET is 405 and no gate-shaped route was introduced.
	if rec := get(t, h, "/api/v1/chat/sessions"); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET chat session = %d, want 405", rec.Code)
	}
	if rec := get(t, h, "/api/v1/chat/approve"); rec.Code != http.StatusNotFound {
		t.Fatalf("GET /api/v1/chat/approve = %d, want 404", rec.Code)
	}
}

func TestChatSessionUnavailableWithoutTokens(t *testing.T) {
	h := &Handler{Client: testClient(t), Namespace: "default"}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/chat/sessions", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("code = %d, want 503", rec.Code)
	}
}

// AC-M9-4: the UI API returns the item's ordered workflow stages (read-only), so the console renders the workflow steps
// without reading the cluster itself.
func TestItemDetailReturnsOrderedWorkflowStages(t *testing.T) {
	item := &factoryv1.WorkItem{
		ObjectMeta: metav1.ObjectMeta{Name: "item-1", Namespace: "default"},
		Spec: factoryv1.WorkItemSpec{
			Title:       "Fix the bug",
			WorkflowRef: &factoryv1.LocalRef{Name: "factory-plan"},
		},
	}
	workflow := &factoryv1.Workflow{
		ObjectMeta: metav1.ObjectMeta{Name: "factory-plan", Namespace: "default"},
		Spec: factoryv1.WorkflowSpec{Phases: []factoryv1.WorkflowPhase{
			{Name: "plan", Stages: []factoryv1.StageSpec{{Name: "classify"}, {Name: "triage"}}},
			{Name: "build", Stages: []factoryv1.StageSpec{{Name: "design"}, {Name: "implement"}}},
		}},
	}
	h := &Handler{Client: testClient(t, item, workflow), Namespace: "default"}

	rec := get(t, h, "/api/v1/workitems/item-1")
	if rec.Code != http.StatusOK {
		t.Fatalf("detail code = %d, want 200", rec.Code)
	}
	var got ItemDetail
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Workflow == nil {
		t.Fatal("detail returned no workflow")
	}
	if got.Workflow.Name != "factory-plan" {
		t.Fatalf("workflow name = %q, want factory-plan", got.Workflow.Name)
	}
	want := []string{"classify", "triage", "design", "implement"}
	if !reflect.DeepEqual(got.Workflow.Stages, want) {
		t.Fatalf("stages = %v, want %v (ordered)", got.Workflow.Stages, want)
	}

	// An item with no workflow yields no workflow (the console shows no steps), not an error.
	plain := &factoryv1.WorkItem{ObjectMeta: metav1.ObjectMeta{Name: "item-2", Namespace: "default"}}
	h2 := &Handler{Client: testClient(t, plain), Namespace: "default"}
	var got2 ItemDetail
	if err := json.Unmarshal(get(t, h2, "/api/v1/workitems/item-2").Body.Bytes(), &got2); err != nil {
		t.Fatal(err)
	}
	if got2.Workflow != nil {
		t.Fatalf("workflow = %+v, want nil", got2.Workflow)
	}
}

// AC-M13-4: the read-only UI API exposes the workflow's phases (name + ordered stages) and the fields the phase view
// needs (item description/context/externalRef/source/created/lastOutcome; run agent/result; check evidence; outbox).
func TestAC_M13_4_ItemDetailExposesPhasesAndPhaseFields(t *testing.T) {
	item := &factoryv1.WorkItem{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "item-1",
			Namespace:         "default",
			CreationTimestamp: metav1.NewTime(time.Date(2026, 11, 28, 10, 0, 0, 0, time.UTC)),
		},
		Spec: factoryv1.WorkItemSpec{
			Title:       "Fix the bug",
			Description: "# Plan\n\n- one\n- two",
			Context:     "The team uses the Rover CLI.",
			SourceRef:   factoryv1.LocalRef{Name: "github"},
			ExternalRef: &factoryv1.ExternalRef{ID: "42", URL: "https://example.test/issues/42"},
			RepositoryRefs: []factoryv1.LocalRef{
				{Name: "repo-a"},
			},
			WorkflowRef: &factoryv1.LocalRef{Name: "factory"},
		},
	}
	item.Status.Phase = "Running"
	item.Status.Stage = "implement"
	item.Status.LastOutcome = "pass"
	workflow := &factoryv1.Workflow{
		ObjectMeta: metav1.ObjectMeta{Name: "factory", Namespace: "default"},
		Spec: factoryv1.WorkflowSpec{Phases: []factoryv1.WorkflowPhase{
			{Name: "inception", Stages: []factoryv1.StageSpec{{Name: "classify"}, {Name: "design"}}},
			{Name: "construction", Stages: []factoryv1.StageSpec{{Name: "implement"}}},
		}},
	}
	run := &factoryv1.AgentRun{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "item-1-implement-r1",
			Namespace:         "default",
			CreationTimestamp: metav1.NewTime(time.Date(2026, 11, 28, 10, 5, 0, 0, time.UTC)),
		},
		Spec: factoryv1.AgentRunSpec{WorkItemRef: factoryv1.LocalRef{Name: "item-1"}, AgentRef: factoryv1.LocalRef{Name: "developer"}, Stage: "implement", Step: "edit"},
	}
	run.Status.Phase = factoryv1.RunSucceeded
	run.Status.Result = &factoryv1.AgentRunResult{Outcome: "pass", Summary: "Implemented the fix.", Questions: []string{"Which branch?"}}
	check := &factoryv1.CheckRun{
		ObjectMeta: metav1.ObjectMeta{Name: "item-1-verify-r1", Namespace: "default"},
		Spec:       factoryv1.CheckRunSpec{WorkItemRef: factoryv1.LocalRef{Name: "item-1"}, Check: "unit-tests", Commit: "c0ffee"},
	}
	check.Status.Phase = factoryv1.CheckRunSucceeded
	check.Status.Result = factoryv1.CheckPass
	check.Status.Evidence = &factoryv1.CheckEvidence{Result: factoryv1.CheckPass, ExitCode: 0, Log: "ok: all tests passed"}
	outbox := &factoryv1.OutboxMessage{
		ObjectMeta: metav1.ObjectMeta{
			Name:            "item-1-comment",
			Namespace:       "default",
			OwnerReferences: []metav1.OwnerReference{{APIVersion: "factory.example.com/v1alpha1", Kind: "WorkItem", Name: "item-1"}},
		},
		Spec: factoryv1.OutboxMessageSpec{Action: "comment", ExternalID: "42"},
	}
	outbox.Status.Phase = factoryv1.OutboxFailed
	outbox.Status.LastError = "the source is unreachable"
	outbox.Status.Result = &runtime.RawExtension{Raw: []byte(`{"url":"https://example.test/pr/7","number":7}`)}

	h := &Handler{Client: testClient(t, item, workflow, run, check, outbox), Namespace: "default"}
	rec := get(t, h, "/api/v1/workitems/item-1")
	if rec.Code != http.StatusOK {
		t.Fatalf("detail code = %d, want 200", rec.Code)
	}
	var got ItemDetail
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}

	// The item's read-only header fields.
	if got.Item.Description != "# Plan\n\n- one\n- two" || got.Item.Context != "The team uses the Rover CLI." {
		t.Fatalf("item description/context = %q / %q", got.Item.Description, got.Item.Context)
	}
	if got.Item.SourceRef == nil || got.Item.SourceRef.Name != "github" {
		t.Fatalf("sourceRef = %+v, want github", got.Item.SourceRef)
	}
	if got.Item.ExternalRef == nil || got.Item.ExternalRef.ID != "42" || got.Item.ExternalRef.URL != "https://example.test/issues/42" {
		t.Fatalf("externalRef = %+v", got.Item.ExternalRef)
	}
	if len(got.Item.RepositoryRefs) != 1 || got.Item.RepositoryRefs[0].Name != "repo-a" {
		t.Fatalf("repositoryRefs = %+v", got.Item.RepositoryRefs)
	}
	if got.Item.CreatedAt != "2026-11-28T10:00:00Z" {
		t.Fatalf("createdAt = %q", got.Item.CreatedAt)
	}
	if got.Item.LastOutcome != "pass" {
		t.Fatalf("lastOutcome = %q, want pass", got.Item.LastOutcome)
	}

	// The workflow's phases: name + ordered stages, alongside the flat stage list.
	if got.Workflow == nil || len(got.Workflow.Phases) != 2 {
		t.Fatalf("workflow phases = %+v", got.Workflow)
	}
	if got.Workflow.Phases[0].Name != "inception" || !reflect.DeepEqual(got.Workflow.Phases[0].Stages, []string{"classify", "design"}) {
		t.Fatalf("phase 0 = %+v", got.Workflow.Phases[0])
	}
	if got.Workflow.Phases[1].Name != "construction" || !reflect.DeepEqual(got.Workflow.Phases[1].Stages, []string{"implement"}) {
		t.Fatalf("phase 1 = %+v", got.Workflow.Phases[1])
	}

	// The run's agent and result.
	if len(got.Runs) != 1 {
		t.Fatalf("runs = %+v", got.Runs)
	}
	if got.Runs[0].AgentRef == nil || got.Runs[0].AgentRef.Name != "developer" {
		t.Fatalf("run agentRef = %+v", got.Runs[0].AgentRef)
	}
	if got.Runs[0].Result == nil || got.Runs[0].Result.Summary != "Implemented the fix." || got.Runs[0].Result.Outcome != "pass" {
		t.Fatalf("run result = %+v", got.Runs[0].Result)
	}
	if len(got.Runs[0].Result.Questions) != 1 || got.Runs[0].Result.Questions[0] != "Which branch?" {
		t.Fatalf("run questions = %+v", got.Runs[0].Result.Questions)
	}

	// The check's evidence.
	if len(got.Checks) != 1 || got.Checks[0].Log != "ok: all tests passed" {
		t.Fatalf("check evidence = %+v", got.Checks)
	}

	// The outbox's error and result.
	if len(got.Outbox) != 1 || got.Outbox[0].LastError != "the source is unreachable" {
		t.Fatalf("outbox = %+v", got.Outbox)
	}
	if got.Outbox[0].Result["url"] != "https://example.test/pr/7" {
		t.Fatalf("outbox result = %+v", got.Outbox[0].Result)
	}
}
