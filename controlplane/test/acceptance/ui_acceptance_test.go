// Acceptance tests for the read-only UI API (ADR-0105).
// Registry: acceptance/criteria.yaml (ADR-0100).
package acceptance

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/transcript"
	"github.com/ron96g/beltwise/controlplane/internal/ui"
)

// uiGet performs a GET and returns the status code and body.
func uiGet(t *testing.T, base, path string) (int, []byte) {
	t.Helper()
	resp, err := http.Get(base + path)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, body
}

func ownedByItem(item string) []metav1.OwnerReference {
	return []metav1.OwnerReference{{APIVersion: factoryv1.GroupVersion.String(), Kind: "WorkItem", Name: item}}
}

// AC-M6-1: the control-plane UI API lists items and returns an item's detail with its children and evidence, on a
// listener separate from the runtime-facing one. It has no write route: a non-GET is 405 and a decide/approve-shaped
// path is 404.
func TestAC_M6_1_UIAPIListAndDetail(t *testing.T) {
	item := &factoryv1.WorkItem{
		ObjectMeta: metav1.ObjectMeta{Name: "item-1", Namespace: "default"},
		Spec:       factoryv1.WorkItemSpec{Title: "Fix the flaky test"},
	}
	item.Status.Phase = factoryv1.WorkItemPhase("Running")
	item.Status.Stage = "verify"
	item.Status.Message = "waiting for the check"
	item.Status.LastCheck = &factoryv1.CheckSummary{Name: "unit-tests", Result: factoryv1.CheckPass, EvidenceRef: "item-1-verify-r1"}

	run := &factoryv1.AgentRun{
		ObjectMeta: metav1.ObjectMeta{Name: "item-1-implement-r1", Namespace: "default", OwnerReferences: ownedByItem("item-1")},
		Spec: factoryv1.AgentRunSpec{
			WorkItemRef: factoryv1.LocalRef{Name: "item-1"}, Stage: "implement", Step: "edit",
		},
	}
	run.Status.Phase = factoryv1.RunSucceeded

	check := &factoryv1.CheckRun{
		ObjectMeta: metav1.ObjectMeta{Name: "item-1-verify-r1", Namespace: "default", OwnerReferences: ownedByItem("item-1")},
		Spec: factoryv1.CheckRunSpec{
			WorkItemRef: factoryv1.LocalRef{Name: "item-1"}, RepositoryRef: factoryv1.LocalRef{Name: "repo-a"},
			Check: "unit-tests", Commit: "c0ffee",
		},
	}
	check.Status.Phase = factoryv1.CheckRunSucceeded
	check.Status.Result = factoryv1.CheckPass
	check.Status.Evidence = &factoryv1.CheckEvidence{Result: factoryv1.CheckPass, ExitCode: 0, Log: "all green"}

	workspace := &factoryv1.Workspace{
		ObjectMeta: metav1.ObjectMeta{Name: "item-1-repo-a", Namespace: "default", OwnerReferences: ownedByItem("item-1")},
		Spec: factoryv1.WorkspaceSpec{
			WorkItemRef: factoryv1.LocalRef{Name: "item-1"}, RepositoryRef: factoryv1.LocalRef{Name: "repo-a"},
		},
	}
	workspace.Status.Phase = factoryv1.WorkspaceReady
	workspace.Status.BaseCommit = "aaaa"

	c := testClient(t, testScheme(t), item, run, check, workspace)
	h := &ui.Handler{Client: c, Recorder: transcript.NewMemory(), Namespace: "default"}

	// The UI API is served on its own listener.
	uiSrv := httptest.NewServer(h)
	defer uiSrv.Close()

	// A stand-in for the runtime-facing services listener: it serves the data plane's routes and nothing else.
	services := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/chat/completions" || r.URL.Path == "/mcp" {
			w.WriteHeader(http.StatusOK)
			return
		}
		http.NotFound(w, r)
	}))
	defer services.Close()

	// The list.
	code, body := uiGet(t, uiSrv.URL, "/api/v1/workitems")
	if code != http.StatusOK {
		t.Fatalf("GET /api/v1/workitems = %d, want 200", code)
	}
	var items []ui.ItemSummary
	if err := json.Unmarshal(body, &items); err != nil {
		t.Fatalf("list body: %v: %s", err, body)
	}
	if len(items) != 1 {
		t.Fatalf("items = %+v, want exactly item-1", items)
	}
	if items[0].Name != "item-1" || items[0].Title != "Fix the flaky test" || items[0].Stage != "verify" {
		t.Fatalf("summary = %+v", items[0])
	}
	if items[0].LastCheck == nil || items[0].LastCheck.Result != factoryv1.CheckPass {
		t.Fatalf("summary lastCheck = %+v, want pass", items[0].LastCheck)
	}

	// The detail: the summary plus the item's children.
	code, body = uiGet(t, uiSrv.URL, "/api/v1/workitems/item-1")
	if code != http.StatusOK {
		t.Fatalf("GET /api/v1/workitems/item-1 = %d, want 200", code)
	}
	var detail ui.ItemDetail
	if err := json.Unmarshal(body, &detail); err != nil {
		t.Fatalf("detail body: %v: %s", err, body)
	}
	if detail.Item.Name != "item-1" || detail.Item.LastCheck == nil || detail.Item.LastCheck.Result != factoryv1.CheckPass {
		t.Fatalf("detail item = %+v, want the summary with its lastCheck", detail.Item)
	}
	if len(detail.Runs) != 1 || detail.Runs[0].Name != "item-1-implement-r1" {
		t.Fatalf("detail runs = %+v, want the item's run (for its transcript)", detail.Runs)
	}
	if len(detail.Checks) != 1 || detail.Checks[0].Result != factoryv1.CheckPass || detail.Checks[0].Commit != "c0ffee" {
		t.Fatalf("detail checks = %+v, want the item's check with its evidence", detail.Checks)
	}
	if len(detail.Workspaces) != 1 || detail.Workspaces[0].BaseCommit != "aaaa" {
		t.Fatalf("detail workspaces = %+v, want the item's pinned workspace", detail.Workspaces)
	}

	// An existing item can't be modified or deleted (a non-GET on it is 405; ADR-0130's only item write is creating a
	// new one), and a decide/approve-shaped path is 404.
	for _, method := range []string{http.MethodPut, http.MethodPatch, http.MethodDelete} {
		req, err := http.NewRequest(method, uiSrv.URL+"/api/v1/workitems/item-1", nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusMethodNotAllowed {
			t.Fatalf("%s /api/v1/workitems/item-1 = %d, want 405", method, resp.StatusCode)
		}
	}
	for _, path := range []string{"/api/v1/approve", "/api/v1/workitems/item-1/decide"} {
		if code, _ := uiGet(t, uiSrv.URL, path); code != http.StatusNotFound {
			t.Fatalf("GET %s = %d, want 404 (no write/decide route)", path, code)
		}
	}

	// Separate listener: the runtime-facing services listener does not serve the UI API.
	if code, _ := uiGet(t, services.URL, "/api/v1/workitems"); code != http.StatusNotFound {
		t.Fatalf("the runtime-facing listener served the UI API (%d), want 404", code)
	}
}

// AC-M6-2: the UI API returns a run's transcript with the factory-observed record kept separate from the
// runtime-reported events, and returns 404 for a run that does not exist in the request's namespace.
func TestAC_M6_2_UITranscriptSeparatesObservedAndReported(t *testing.T) {
	recorder := transcript.NewMemory()
	ctx := context.Background()
	if err := recorder.Observe(ctx, "run-1", "model", "a prompt"); err != nil {
		t.Fatal(err)
	}
	if err := recorder.Observe(ctx, "run-1", "tool:read_file", `{"path":"a.go"}`); err != nil {
		t.Fatal(err)
	}
	if err := recorder.Report(ctx, "run-1", 1, "assistant", "a reported line"); err != nil {
		t.Fatal(err)
	}

	// run-1 is in the default namespace; run-other exists, but in another namespace, so the query must not see it.
	run := &factoryv1.AgentRun{
		ObjectMeta: metav1.ObjectMeta{Name: "run-1", Namespace: "default"},
		Spec:       factoryv1.AgentRunSpec{WorkItemRef: factoryv1.LocalRef{Name: "item-1"}},
	}
	otherRun := &factoryv1.AgentRun{
		ObjectMeta: metav1.ObjectMeta{Name: "run-other", Namespace: "other"},
		Spec:       factoryv1.AgentRunSpec{WorkItemRef: factoryv1.LocalRef{Name: "item-2"}},
	}

	h := &ui.Handler{Client: testClient(t, testScheme(t), run, otherRun), Recorder: recorder, Namespace: "default"}
	srv := httptest.NewServer(h)
	defer srv.Close()

	code, body := uiGet(t, srv.URL, "/api/v1/transcripts/run-1")
	if code != http.StatusOK {
		t.Fatalf("GET /api/v1/transcripts/run-1 = %d, want 200", code)
	}
	var tr ui.Transcript
	if err := json.Unmarshal(body, &tr); err != nil {
		t.Fatalf("transcript body: %v: %s", err, body)
	}
	if tr.Run != "run-1" {
		t.Fatalf("run = %q, want run-1", tr.Run)
	}
	if len(tr.Observed) != 2 {
		t.Fatalf("observed = %+v, want the two factory-observed entries", tr.Observed)
	}
	if tr.Observed[0].Role != "model" || tr.Observed[1].Role != "tool:read_file" {
		t.Fatalf("observed = %+v, want model then tool:read_file", tr.Observed)
	}
	if len(tr.Reported) != 1 || tr.Reported[0].Content != "a reported line" || tr.Reported[0].Role != "assistant" {
		t.Fatalf("reported = %+v, want the one runtime-reported event", tr.Reported)
	}
	// Kept apart: the reported event never appears in the observed array.
	for _, e := range tr.Observed {
		if e.Content == "a reported line" {
			t.Fatalf("the reported event leaked into observed: %+v", tr.Observed)
		}
	}

	// Namespace-scoped: a run that exists only in another namespace, and one that does not exist at all, are 404.
	if code, _ := uiGet(t, srv.URL, "/api/v1/transcripts/run-other"); code != http.StatusNotFound {
		t.Fatalf("GET a run in another namespace = %d, want 404 (the query is namespace-scoped)", code)
	}
	if code, _ := uiGet(t, srv.URL, "/api/v1/transcripts/does-not-exist"); code != http.StatusNotFound {
		t.Fatalf("GET an unknown run = %d, want 404", code)
	}
}
