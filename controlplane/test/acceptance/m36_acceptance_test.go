// Acceptance tests for M36 — see what is happening now (ADR-0152). Registry: acceptance/criteria.yaml.
package acceptance

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/checks"
	"github.com/ron96g/beltwise/controlplane/internal/controller"
	"github.com/ron96g/beltwise/controlplane/internal/repository"
	runtimepkg "github.com/ron96g/beltwise/controlplane/internal/runtime"
	"github.com/ron96g/beltwise/controlplane/internal/tokens"
	"github.com/ron96g/beltwise/controlplane/internal/transcript"
	"github.com/ron96g/beltwise/controlplane/internal/ui"
)

// AC-M36-1: a run's reported events reach the transcript while it is still running (each poll records them), and the
// item detail's activity names the running agent, its model calls and its latest activity.
func TestAC_M36_1_RunActivityIsLive(t *testing.T) {
	recorder := transcript.NewMemory()
	run := agentRun("run-1")
	run.Spec.WorkItemRef = factoryv1.LocalRef{Name: "item-1"}
	run.Spec.Unit = "U1"
	scheme := testScheme(t)
	c := testClient(t, scheme, run, itemOf("item-1", "wf"))
	dp := runtimepkg.NewFake() // never done: the run keeps running
	dp.Events = []runtimepkg.Event{{Seq: 1, Role: "tool:bash", Content: "go build ./..."}}
	r := &controller.AgentRunReconciler{Client: c, Scheme: scheme, Provider: dp, Recorder: recorder, Tokens: tokens.NewIssuer()}
	reconcile(t, r, "run-1")
	reconcile(t, r, "run-1")
	_ = recorder.Observe(context.Background(), "run-1", "model", "call")
	var got factoryv1.AgentRun
	_ = c.Get(context.Background(), types.NamespacedName{Namespace: "default", Name: "run-1"}, &got)
	if got.Status.Phase != factoryv1.RunRunning {
		t.Fatalf("phase = %q, want Running", got.Status.Phase)
	}
	reported := 0
	for _, e := range recorder.Snapshot("run-1") {
		if e.Source == transcript.Reported {
			reported++
		}
	}
	if reported != 1 {
		t.Fatalf("reported events while running = %d, want 1", reported)
	}
	base := uiServer(t, &ui.Handler{Client: c, Recorder: recorder, Namespace: "default", StaleAfter: 7 * time.Minute})
	_, out := uiGet(t, base, "/api/v1/workitems/item-1")
	var d ui.ItemDetail
	_ = json.Unmarshal(out, &d)
	if len(d.Activity) != 1 || d.StaleAfterSeconds != 420 {
		t.Fatalf("activity = %+v stale = %d", d.Activity, d.StaleAfterSeconds)
	}
	a := d.Activity[0]
	if a.Kind != "run" || a.Unit != "U1" || a.ModelCalls != 1 || a.LastAt == "" || a.Phase != "Running" {
		t.Fatalf("run activity = %+v", a)
	}
}

// AC-M36-2: a running check's output is appended to its live log while the command runs (before the evidence exists),
// and the item's activity shows the running check with its last output.
func TestAC_M36_2_CheckOutputIsLiveWhileRunning(t *testing.T) {
	scheme := testScheme(t)
	cr := &factoryv1.CheckRun{ObjectMeta: metav1.ObjectMeta{Name: "item-1-build", Namespace: "default"},
		Spec: factoryv1.CheckRunSpec{WorkItemRef: factoryv1.LocalRef{Name: "item-1"}, RepositoryRef: factoryv1.LocalRef{Name: "repo-a"}, Check: "build", Commit: "c0ffee"}}
	c := testClient(t, scheme, cr, itemOf("item-1", "wf"))
	hold := make(chan struct{})
	exec := &checks.FakeExecutor{LiveLines: []string{"downloading go1.26.11", "building admin"}, Hold: hold}
	logs := transcript.NewMemory()
	r := &controller.CheckRunReconciler{Client: c, Scheme: scheme, Executor: exec, Logs: logs,
		Resolver: &repository.MemoryResolver{Repos: map[string]repository.Repository{"repo-a": {Name: "repo-a", Checks: map[string]repository.Check{"build": {Command: "make build"}}}}}}
	done := make(chan error, 1)
	go func() {
		_, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: cr.Name}})
		done <- err
	}()
	base := uiServer(t, &ui.Handler{Client: c, Recorder: logs, Namespace: "default"})
	var page ui.CheckLogPage
	for i := 0; i < 100 && len(page.Entries) < 2; i++ {
		_, out := uiGet(t, base, "/api/v1/checkruns/"+cr.Name+"/log")
		_ = json.Unmarshal(out, &page)
		time.Sleep(10 * time.Millisecond)
	}
	if len(page.Entries) != 2 || !strings.Contains(page.Entries[0].Content, "downloading go1.26.11") || page.Done || page.Phase != "Running" {
		t.Fatalf("live log while running = %+v", page)
	}
	_, out := uiGet(t, base, "/api/v1/workitems/item-1")
	var d ui.ItemDetail
	_ = json.Unmarshal(out, &d)
	if len(d.Activity) != 1 || d.Activity[0].Kind != "check" || d.Activity[0].Check != "repo-a/build" || d.Activity[0].Last != "output" {
		t.Fatalf("activity = %+v", d.Activity)
	}
	close(hold)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	_, out = uiGet(t, base, fmt.Sprintf("/api/v1/checkruns/%s/log?after=%d", cr.Name, page.Next))
	var tail ui.CheckLogPage
	_ = json.Unmarshal(out, &tail)
	if !tail.Done || len(tail.Entries) != 0 {
		t.Fatalf("after the check = %+v", tail)
	}
}

// AC-M36-3: the log route pages after a sequence and bounds a page, redacts secrets, is scoped to a CheckRun of the
// namespace (404 otherwise) and is read-only (405).
func TestAC_M36_3_CheckLogRoute(t *testing.T) {
	scheme := testScheme(t)
	cr := &factoryv1.CheckRun{ObjectMeta: metav1.ObjectMeta{Name: "c1", Namespace: "default"},
		Spec: factoryv1.CheckRunSpec{WorkItemRef: factoryv1.LocalRef{Name: "item-1"}, Check: "build", Commit: "c"}}
	c := testClient(t, scheme, cr)
	logs := transcript.NewMemory()
	ctx := context.Background()
	_ = logs.Observe(ctx, transcript.CheckLogKey("c1"), "log", "Authorization: Bearer abc123 GITHUB_TOKEN=ghp_aaaaaaaaaaaaaaaaaaaaaaaa\n")
	big := strings.Repeat("x", 40<<10)
	_ = logs.Observe(ctx, transcript.CheckLogKey("c1"), "log", big)
	_ = logs.Observe(ctx, transcript.CheckLogKey("c1"), "log", big)
	base := uiServer(t, &ui.Handler{Client: c, Recorder: logs, Namespace: "default"})
	var p ui.CheckLogPage
	_, out := uiGet(t, base, "/api/v1/checkruns/c1/log")
	_ = json.Unmarshal(out, &p)
	if len(p.Entries) != 2 || p.Next != 2 || strings.Contains(p.Entries[0].Content, "abc123") || strings.Contains(p.Entries[0].Content, "ghp_") {
		t.Fatalf("first page = %d entries next %d: %.120q", len(p.Entries), p.Next, p.Entries[0].Content)
	}
	_, out = uiGet(t, base, "/api/v1/checkruns/c1/log?after=2")
	_ = json.Unmarshal(out, &p)
	if len(p.Entries) != 1 || p.Entries[0].Seq != 3 {
		t.Fatalf("second page = %+v", p.Entries)
	}
	if code, _ := uiGet(t, base, "/api/v1/checkruns/other/log"); code != http.StatusNotFound {
		t.Fatalf("unknown check = %d", code)
	}
	if code, _ := uiPostJSON(t, base, "/api/v1/checkruns/c1/log", `{}`); code != http.StatusMethodNotAllowed {
		t.Fatalf("POST = %d", code)
	}
}
