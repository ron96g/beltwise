// Acceptance tests for the usable console (M24, ADR-0133): restart, the phase → stages projection and live updates.
// Registry: acceptance/criteria.yaml (ADR-0100).
package acceptance

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/changefeed"
	"github.com/ron96g/beltwise/controlplane/internal/controller"
	"github.com/ron96g/beltwise/controlplane/internal/restart"
	"github.com/ron96g/beltwise/controlplane/internal/transcript"
	"github.com/ron96g/beltwise/controlplane/internal/ui"
)

// restartWorkflow is plan (agent + human approval) → build (agent) → review (agent + human approval).
func restartWorkflow() *factoryv1.Workflow {
	approval := func(s *factoryv1.StageSpec) { s.Gate = &factoryv1.GateSpec{Type: "human-approval"} }
	agent := func(name string) func(*factoryv1.StageSpec) {
		return func(s *factoryv1.StageSpec) { s.AgentRef = &factoryv1.LocalRef{Name: name} }
	}
	return workflowOf("restartable",
		stage("plan", agent("planner"), approval, func(s *factoryv1.StageSpec) {
			s.Gate.Routes = map[string]factoryv1.GateRoute{"approve": {Next: "build"}}
		}),
		stage("build", agent("developer")),
		stage("review", agent("reviewer"), approval),
	)
}

func requestRestart(t *testing.T, c client.Client, name, id, stage string) {
	t.Helper()
	item := getItem(t, c, name)
	item.Spec.Restart = &factoryv1.RestartRequest{ID: id, Stage: stage}
	if err := c.Update(context.Background(), item); err != nil {
		t.Fatal(err)
	}
}

func reconcileItem(t *testing.T, wi *controller.WorkItemReconciler, name string) {
	t.Helper()
	if _, err := wi.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: name, Namespace: "default"}}); err != nil {
		t.Fatalf("workitem reconcile: %v", err)
	}
}

func approveOpen(t *testing.T, c client.Client, stage string) {
	t.Helper()
	for _, a := range listApprovals(t, c) {
		if a.Spec.Stage == stage && a.Spec.Decision == "" && !factoryv1.IsSuperseded(a.Labels) {
			a.Spec.Decision = "approve"
			if err := c.Update(context.Background(), &a); err != nil {
				t.Fatal(err)
			}
			return
		}
	}
	t.Fatalf("no open approval at %s", stage)
}

// driveToReview takes the item through plan (approved) and build to the review gate.
func driveToReview(t *testing.T, wi *controller.WorkItemReconciler, ar *controller.AgentRunReconciler, c client.Client) {
	t.Helper()
	drive(t, wi, ar, c, "item-r", reached("AwaitingApproval"))
	approveOpen(t, c, "plan")
	drive(t, wi, ar, c, "item-r", func(i *factoryv1.WorkItem) bool {
		return i.Status.Stage == "review" && i.Status.Phase == "AwaitingApproval"
	})
}

// AC-M24-1: a restart is handled exactly once per id, re-entering the requested (default: first) stage with a fresh round.
func TestAC_M24_1_RestartExactlyOncePerID(t *testing.T) {
	scheme := testScheme(t)
	c := testClient(t, scheme, restartWorkflow(), itemOf("item-r", "restartable"))
	wi, ar := reconcilers(scheme, c, doneFake())
	driveToReview(t, wi, ar, c)
	before := getItem(t, c, "item-r").Status.Round

	requestRestart(t, c, "item-r", "r1", "build")
	reconcileItem(t, wi, "item-r")
	got := getItem(t, c, "item-r")
	if got.Status.Stage != "build" || got.Status.RestartHandled != "r1" || got.Status.Round != before+1 || got.Status.Phase != "Running" {
		t.Fatalf("after restart: stage=%q handled=%q round=%d (was %d) phase=%q", got.Status.Stage, got.Status.RestartHandled, got.Status.Round, before, got.Status.Phase)
	}
	// Re-reconciling the same id never restarts again: the engine proceeds normally (a fresh build run), no new round.
	round := got.Status.Round
	reconcileItem(t, wi, "item-r")
	if got := getItem(t, c, "item-r"); got.Status.Round != round || got.Status.Stage != "build" {
		t.Fatalf("same id re-handled: round=%d stage=%q", got.Status.Round, got.Status.Stage)
	}

	// A new id with no stage restarts from the first stage.
	requestRestart(t, c, "item-r", "r2", "")
	reconcileItem(t, wi, "item-r")
	if got := getItem(t, c, "item-r"); got.Status.Stage != "plan" || got.Status.RestartHandled != "r2" {
		t.Fatalf("default restart: stage=%q handled=%q", got.Status.Stage, got.Status.RestartHandled)
	}
}

// AC-M24-2: a restart supersedes the restarted and later stages' children (history kept); the engine ignores them and a
// superseded open approval can no longer advance the item.
func TestAC_M24_2_RestartSupersedesAndGatesIgnoreSuperseded(t *testing.T) {
	scheme := testScheme(t)
	c := testClient(t, scheme, restartWorkflow(), itemOf("item-r", "restartable"))
	wi, ar := reconcilers(scheme, c, doneFake())
	driveToReview(t, wi, ar, c)
	runsBefore := len(listAgentRuns(t, c))

	requestRestart(t, c, "item-r", "r1", "build")
	reconcileItem(t, wi, "item-r")

	for _, run := range listAgentRuns(t, c) {
		want := run.Spec.Stage != "plan"
		if got := run.Labels[factoryv1.RestartSupersededLabel] == "r1"; got != want {
			t.Fatalf("run %s (stage %s) superseded=%v, want %v", run.Name, run.Spec.Stage, got, want)
		}
	}
	var reviewApproval factoryv1.Approval
	for _, a := range listApprovals(t, c) {
		switch a.Spec.Stage {
		case "plan":
			if factoryv1.IsSuperseded(a.Labels) {
				t.Fatalf("the decided plan approval was superseded")
			}
		case "review":
			if a.Labels[factoryv1.RestartSupersededLabel] != "r1" {
				t.Fatalf("the open review approval was not superseded: %v", a.Labels)
			}
			reviewApproval = a
		}
	}
	// The superseded approval reads Superseded, and approving it does not advance the item.
	apr := &controller.ApprovalReconciler{Client: c, Scheme: scheme}
	if _, err := apr.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: reviewApproval.Name, Namespace: "default"}}); err != nil {
		t.Fatal(err)
	}
	var a factoryv1.Approval
	if err := c.Get(context.Background(), types.NamespacedName{Name: reviewApproval.Name, Namespace: "default"}, &a); err != nil {
		t.Fatal(err)
	}
	if a.Status.Phase != "Superseded" {
		t.Fatalf("superseded approval phase = %q", a.Status.Phase)
	}
	a.Spec.Decision = "approve"
	if err := c.Update(context.Background(), &a); err != nil {
		t.Fatal(err)
	}
	// The engine creates a fresh build run and returns to the review gate, waiting for a new approval.
	got := drive(t, wi, ar, c, "item-r", func(i *factoryv1.WorkItem) bool {
		return i.Status.Stage == "review" && i.Status.Phase == "AwaitingApproval"
	})
	if got.Status.Phase == "Done" {
		t.Fatalf("a superseded approval advanced the item")
	}
	if n := len(listAgentRuns(t, c)); n <= runsBefore {
		t.Fatalf("no fresh run after the restart: %d runs (was %d)", n, runsBefore)
	}
	open := 0
	for _, ap := range listApprovals(t, c) {
		if ap.Spec.Stage == "review" && !factoryv1.IsSuperseded(ap.Labels) && ap.Spec.Decision == "" {
			open++
		}
	}
	if open != 1 {
		t.Fatalf("fresh open review approvals = %d, want 1", open)
	}
}

// AC-M24-3: a restart revives a Failed item; an unknown stage is a Warning event, handled, with no other change.
func TestAC_M24_3_RestartRevivesFailedAndIgnoresUnknownStage(t *testing.T) {
	scheme := testScheme(t)
	item := itemOf("item-r", "restartable")
	c := testClient(t, scheme, restartWorkflow(), item)
	recorder := record.NewFakeRecorder(10)
	wi, ar := reconcilers(scheme, c, doneFake())
	wi.Events = recorder
	drive(t, wi, ar, c, "item-r", reached("AwaitingApproval"))

	failed := getItem(t, c, "item-r")
	failed.Status.Phase = "Failed"
	failed.Status.Message = "boom"
	if err := c.Status().Update(context.Background(), failed); err != nil {
		t.Fatal(err)
	}

	requestRestart(t, c, "item-r", "bad", "no-such-stage")
	reconcileItem(t, wi, "item-r")
	got := getItem(t, c, "item-r")
	if got.Status.Phase != "Failed" || got.Status.RestartHandled != "bad" || got.Status.Stage != failed.Status.Stage || got.Status.Round != failed.Status.Round {
		t.Fatalf("unknown stage changed the item: %+v", got.Status)
	}
	select {
	case ev := <-recorder.Events:
		if !strings.HasPrefix(ev, corev1.EventTypeWarning+" RestartIgnored") {
			t.Fatalf("event = %q, want a RestartIgnored warning", ev)
		}
	default:
		t.Fatalf("no warning event recorded")
	}

	requestRestart(t, c, "item-r", "revive", "")
	got = drive(t, wi, ar, c, "item-r", reached("AwaitingApproval"))
	if got.Status.RestartHandled != "revive" || got.Status.Stage != "plan" {
		t.Fatalf("revived item: %+v", got.Status)
	}
}

// AC-M24-4: the restart route writes spec.restart only, POST-only, UI listener only, 404/400/405/503.
func TestAC_M24_4_RestartRoute(t *testing.T) {
	scheme := testScheme(t)
	c := testClient(t, scheme, restartWorkflow(), itemOf("item-r", "restartable"))
	h := &ui.Handler{Client: c, Recorder: transcript.NewMemory(), Namespace: "default", Restart: &restart.Requester{Client: c}}
	base := uiServer(t, h)

	code, body := uiPostJSON(t, base, "/api/v1/workitems/item-r/restart", `{"stage":"build"}`)
	if code != http.StatusAccepted {
		t.Fatalf("POST restart = %d: %s", code, body)
	}
	var res struct{ ID string }
	if err := json.Unmarshal(body, &res); err != nil || res.ID == "" {
		t.Fatalf("restart body: %v %s", err, body)
	}
	item := getItem(t, c, "item-r")
	if item.Spec.Restart == nil || item.Spec.Restart.ID != res.ID || item.Spec.Restart.Stage != "build" {
		t.Fatalf("spec.restart = %+v", item.Spec.Restart)
	}
	if item.Status.RestartHandled != "" || item.Status.Phase != "" {
		t.Fatalf("the route wrote status: %+v", item.Status)
	}
	if code, _ := uiPostJSON(t, base, "/api/v1/workitems/item-r/restart", ""); code != http.StatusAccepted {
		t.Fatalf("empty body = %d, want 202", code)
	}
	if code, _ := uiPostJSON(t, base, "/api/v1/workitems/missing/restart", `{}`); code != http.StatusNotFound {
		t.Fatalf("unknown item = %d, want 404", code)
	}
	if code, _ := uiPostJSON(t, base, "/api/v1/workitems/item-r/restart", `{"stage":"nope"}`); code != http.StatusBadRequest {
		t.Fatalf("unknown stage = %d, want 400", code)
	}
	if code, _ := uiGet(t, base, "/api/v1/workitems/item-r/restart"); code != http.StatusMethodNotAllowed {
		t.Fatalf("GET restart = %d, want 405", code)
	}
	nilPort := uiServer(t, &ui.Handler{Client: c, Namespace: "default"})
	if code, _ := uiPostJSON(t, nilPort, "/api/v1/workitems/item-r/restart", `{}`); code != http.StatusServiceUnavailable {
		t.Fatalf("nil port = %d, want 503", code)
	}
	// The runtime-facing services listener is a different mux with no UI routes (SEC-15/16).
	services := uiServer(t, http.NewServeMux())
	if code, _ := uiPostJSON(t, services, "/api/v1/workitems/item-r/restart", `{}`); code != http.StatusNotFound {
		t.Fatalf("services listener served restart: %d", code)
	}
}

// AC-M24-5: the item detail exposes per-stage state with phase membership, gate state and steps.
func TestAC_M24_5_ItemDetailStages(t *testing.T) {
	scheme := testScheme(t)
	c := testClient(t, scheme, restartWorkflow(), itemOf("item-r", "restartable"))
	wi, ar := reconcilers(scheme, c, doneFake())
	driveToReview(t, wi, ar, c)
	requestRestart(t, c, "item-r", "r1", "build")
	reconcileItem(t, wi, "item-r")

	base := uiServer(t, &ui.Handler{Client: c, Recorder: transcript.NewMemory(), Namespace: "default"})
	code, body := uiGet(t, base, "/api/v1/workitems/item-r")
	if code != http.StatusOK {
		t.Fatalf("detail = %d", code)
	}
	var d ui.ItemDetail
	if err := json.Unmarshal(body, &d); err != nil {
		t.Fatal(err)
	}
	if len(d.Stages) != 3 {
		t.Fatalf("stages = %+v", d.Stages)
	}
	want := map[string]string{"plan": "done", "build": "active", "review": "superseded"}
	for _, s := range d.Stages {
		if s.Phase != "main" || s.State != want[s.Name] {
			t.Fatalf("stage %s: phase=%q state=%q, want main/%s", s.Name, s.Phase, s.State, want[s.Name])
		}
	}
	plan := d.Stages[0]
	if plan.GateType != "human-approval" || plan.GateState != "Approved" || len(plan.Steps) != 1 || plan.Steps[0].Run == "" || plan.Steps[0].Phase != "Succeeded" {
		t.Fatalf("plan stage = %+v", plan)
	}
	if review := d.Stages[2]; len(review.Steps) != 1 || review.Steps[0].Run != "" || review.GateState != "" {
		t.Fatalf("superseded review shows live state: %+v", review)
	}
	superseded := 0
	for _, r := range d.Runs {
		if r.Superseded {
			superseded++
		}
	}
	if superseded == 0 {
		t.Fatalf("no run carries the superseded flag")
	}
}

// AC-M24-6: the events stream is fed by the informer cache, filters by namespace and item, and sends heartbeats.
func TestAC_M24_6_EventStreamFromInformers(t *testing.T) {
	c := definitionClient(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	for _, ns := range []string{"m24-events", "m24-other"} {
		if err := c.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}}); err != nil {
			t.Fatal(err)
		}
	}
	informers, err := cache.New(defEnv.Config, cache.Options{Scheme: c.Scheme()})
	if err != nil {
		t.Fatal(err)
	}
	feed := changefeed.NewBroadcaster("")
	go func() { _ = informers.Start(ctx) }()
	if err := feed.Watch(ctx, informers, c.Scheme(), changefeed.Kinds()); err != nil {
		t.Fatal(err)
	}
	informers.WaitForCacheSync(ctx)

	base := uiServer(t, &ui.Handler{Client: c, Namespace: "m24-events", Events: feed, Heartbeat: 100 * time.Millisecond})
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/v1/events?item=wanted", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("content-type = %q", ct)
	}
	lines := make(chan string, 64)
	go func() {
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			lines <- sc.Text()
		}
		close(lines)
	}()
	waitFor := func(match func(string) bool) string {
		t.Helper()
		deadline := time.After(10 * time.Second)
		for {
			select {
			case l, ok := <-lines:
				if !ok {
					t.Fatalf("stream closed")
				}
				if match(l) {
					return l
				}
			case <-deadline:
				t.Fatalf("timed out waiting for a line")
			}
		}
	}
	waitFor(func(l string) bool { return l == "event: ready" })

	mk := func(ns, name string) *factoryv1.WorkItem {
		return &factoryv1.WorkItem{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
			Spec: factoryv1.WorkItemSpec{Title: name, SourceRef: factoryv1.LocalRef{Name: "manual"}}}
	}
	// Another namespace and another item are filtered out; the wanted item's change arrives.
	for _, o := range []*factoryv1.WorkItem{mk("m24-other", "wanted"), mk("m24-events", "unwanted"), mk("m24-events", "wanted")} {
		if err := c.Create(ctx, o); err != nil {
			t.Fatal(err)
		}
	}
	line := waitFor(func(l string) bool { return strings.HasPrefix(l, `data: {"`) })
	var ev ui.ChangeEvent
	if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &ev); err != nil {
		t.Fatal(err)
	}
	if ev.Kind != "WorkItem" || ev.Name != "wanted" || ev.Namespace != "m24-events" || ev.Item != "wanted" {
		t.Fatalf("event = %+v", ev)
	}
	if strings.Contains(line, "spec") || strings.Contains(line, "status") {
		t.Fatalf("event leaks the object: %s", line)
	}
	// A child owned by the item is attributed to it.
	owner := getWorkItemIn(t, c, "m24-events", "wanted")
	art := &factoryv1.Artifact{
		ObjectMeta: metav1.ObjectMeta{Name: "wanted-a", Namespace: "m24-events", OwnerReferences: []metav1.OwnerReference{{
			APIVersion: factoryv1.GroupVersion.String(), Kind: "WorkItem", Name: owner.Name, UID: owner.UID}}},
		Spec: factoryv1.ArtifactSpec{WorkItemRef: factoryv1.LocalRef{Name: "wanted"}, Stage: "s",
			ArtifactTypeRef: factoryv1.LocalRef{Name: "t"}, Content: "x"},
	}
	if err := c.Create(ctx, art); err != nil {
		t.Fatal(err)
	}
	line = waitFor(func(l string) bool { return strings.Contains(l, `"kind":"Artifact"`) })
	if !strings.Contains(line, `"item":"wanted"`) {
		t.Fatalf("child event not attributed: %s", line)
	}
	waitFor(func(l string) bool { return l == ": heartbeat" })
}

func getWorkItemIn(t *testing.T, c client.Client, ns, name string) *factoryv1.WorkItem {
	t.Helper()
	var item factoryv1.WorkItem
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: ns, Name: name}, &item); err != nil {
		t.Fatal(err)
	}
	return &item
}

// AC-M24-11: the UI API exposes the data-plane backend name read-only, and nothing else about it.
func TestAC_M24_11_DataPlaneBackendStatus(t *testing.T) {
	scheme := testScheme(t)
	c := testClient(t, scheme)
	for backend, want := range map[string]string{"bwrap": "bwrap", "fake": "fake", "": "unknown"} {
		base := uiServer(t, &ui.Handler{Client: c, Namespace: "default", DataPlane: backend})
		code, body := uiGet(t, base, "/api/v1/status")
		if code != http.StatusOK {
			t.Fatalf("status = %d", code)
		}
		var got map[string]map[string]string
		if err := json.Unmarshal(body, &got); err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 || len(got["dataPlane"]) != 1 || got["dataPlane"]["backend"] != want {
			t.Fatalf("status for %q = %s, want only dataPlane.backend=%s", backend, body, want)
		}
		if code, _ := uiPostJSON(t, base, "/api/v1/status", "{}"); code != http.StatusMethodNotAllowed {
			t.Fatalf("POST status = %d, want 405", code)
		}
	}
}

// AC-M24-12: a failed AgentRun fails the item with a message naming the run and its reason (even when the reason is
// only on the run's Ready condition), and the item detail lists the failed children (run, workspace) with their reason.
func TestAC_M24_12_FailuresAreVisible(t *testing.T) {
	scheme := testScheme(t)
	wf := workflowOf("failing", stage("analyze", func(s *factoryv1.StageSpec) { s.AgentRef = &factoryv1.LocalRef{Name: "analyst"} }))
	ws := &factoryv1.Workspace{
		ObjectMeta: metav1.ObjectMeta{Name: "item-f-repo", Namespace: "default"},
		Spec:       factoryv1.WorkspaceSpec{WorkItemRef: factoryv1.LocalRef{Name: "item-f"}, RepositoryRef: factoryv1.LocalRef{Name: "repo"}},
	}
	c := testClient(t, scheme, wf, itemOf("item-f", "failing"), ws)
	wi, _ := reconcilers(scheme, c, nil)
	reconcileItem(t, wi, "item-f") // enter the stage
	reconcileItem(t, wi, "item-f") // create the run

	runs := listAgentRuns(t, c)
	if len(runs) != 1 {
		t.Fatalf("runs = %d", len(runs))
	}
	run := runs[0]
	run.Status.Phase = factoryv1.RunFailed
	run.Status.Conditions = []metav1.Condition{{Type: "Ready", Status: metav1.ConditionFalse, Reason: "RunFailed",
		Message: `no model provider maps "tier:coding"`, LastTransitionTime: metav1.Now()}}
	if err := c.Status().Update(context.Background(), &run); err != nil {
		t.Fatal(err)
	}
	ws.Status.Phase = factoryv1.WorkspaceFailed
	ws.Status.Message = "could not fetch the base"
	if err := c.Status().Update(context.Background(), ws); err != nil {
		t.Fatal(err)
	}
	reconcileItem(t, wi, "item-f")
	item := getItem(t, c, "item-f")
	wantMsg := `agent run ` + run.Name + ` failed: no model provider maps "tier:coding"`
	if item.Status.Phase != "Failed" || item.Status.Message != wantMsg {
		t.Fatalf("item = %s %q, want Failed %q", item.Status.Phase, item.Status.Message, wantMsg)
	}

	base := uiServer(t, &ui.Handler{Client: c, Recorder: transcript.NewMemory(), Namespace: "default"})
	_, body := uiGet(t, base, "/api/v1/workitems/item-f")
	var d ui.ItemDetail
	if err := json.Unmarshal(body, &d); err != nil {
		t.Fatal(err)
	}
	got := map[string]ui.FailureSummary{}
	for _, f := range d.Failures {
		got[f.Kind] = f
	}
	if f := got["AgentRun"]; f.Name != run.Name || f.Stage != "analyze" || f.Message != `no model provider maps "tier:coding"` {
		t.Fatalf("run failure = %+v", f)
	}
	if f := got["Workspace"]; f.Name != "item-f-repo" || f.Message != "could not fetch the base" {
		t.Fatalf("workspace failure = %+v", f)
	}
	if d.Item.Phase != "Failed" || d.Item.Message != wantMsg {
		t.Fatalf("item summary = %+v", d.Item)
	}
	if d.Stages[0].State != "failed" {
		t.Fatalf("stage state = %q, want failed", d.Stages[0].State)
	}
}
