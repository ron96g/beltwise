// Acceptance tests for C29 — recovery: classify, retry the smallest unit, never stall (ADR-0178).
// Registry: acceptance/criteria.yaml.
package acceptance

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/backend"
	"github.com/ron96g/beltwise/controlplane/internal/checks"
	"github.com/ron96g/beltwise/controlplane/internal/controller"
	"github.com/ron96g/beltwise/controlplane/internal/dataplane"
	"github.com/ron96g/beltwise/controlplane/internal/outbox"
	"github.com/ron96g/beltwise/controlplane/internal/retry"
	runtimepkg "github.com/ron96g/beltwise/controlplane/internal/runtime"
	"github.com/ron96g/beltwise/controlplane/internal/transcript"
	"github.com/ron96g/beltwise/controlplane/internal/ui"
)

func c29Item(name, workflow string, outputs ...string) *factoryv1.WorkItem {
	return itemOf(name, workflow)
}

func c29RunNames(t *testing.T, c client.Client, stage string) []string {
	t.Helper()
	var out []string
	for _, r := range listAgentRuns(t, c) {
		if r.Spec.Stage == stage && !factoryv1.IsSuperseded(r.Labels) {
			out = append(out, r.Name)
		}
	}
	return out
}

func c29HasInput(t *testing.T, dp *runtimepkg.Fake, run, typ string) string {
	t.Helper()
	spec, ok := dp.Spec("default", "item-1", run)
	if !ok {
		t.Fatalf("run %q was not started", run)
	}
	for _, in := range spec.Inputs {
		if in.Type == typ {
			return in.Content
		}
	}
	return ""
}

// AC-C29-1: AgentRun.status.failureClass is the sibling of CheckRun's: infrastructure/agent on failures, agent on an
// incomplete succeeded run, with the reason preserved.
func TestAC_C29_1_AgentRunFailureClass(t *testing.T) {
	cases := []struct {
		name      string
		result    runtimepkg.RunResult
		outputs   []string
		wantPhase factoryv1.RunPhase
		wantClass string
	}{
		{"infrastructure", runtimepkg.RunResult{Status: runtimepkg.RunFailed, Message: "sandbox crashed", FailureClass: runtimepkg.FailureInfrastructure},
			nil, factoryv1.RunFailed, factoryv1.FailureClassInfrastructure},
		{"agent", runtimepkg.RunResult{Status: runtimepkg.RunFailed, Message: "step budget reached"},
			nil, factoryv1.RunFailed, factoryv1.FailureClassAgent},
		{"incomplete", runtimepkg.RunResult{Status: runtimepkg.RunSucceeded, Outcome: "pass"},
			[]string{"implementation-plan"}, factoryv1.RunSucceeded, factoryv1.FailureClassAgent},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			scheme := testScheme(t)
			run := planRun("run-1", "plan")
			run.Spec.Outputs = tc.outputs
			objs := []client.Object{planItem("item-1"), run, artifactTypeResource(t, "implementation-plan")}
			c := testClient(t, scheme, objs...)
			dp := runtimepkg.NewFake()
			dp.Done = true
			dp.Result = tc.result
			r := &controller.AgentRunReconciler{Client: c, Scheme: scheme, Provider: dp, ArtifactTypes: artifactResolver(c)}
			reconcile(t, r, "run-1")
			reconcile(t, r, "run-1")
			got := getRun(t, c, "run-1")
			if got.Status.Phase != tc.wantPhase || got.Status.FailureClass != tc.wantClass {
				t.Fatalf("phase/class = %q/%q, want %q/%q (message %q)", got.Status.Phase, got.Status.FailureClass, tc.wantPhase, tc.wantClass, got.Status.Message)
			}
			if tc.result.Status == runtimepkg.RunFailed && !strings.Contains(got.Status.Message, tc.result.Message) {
				t.Fatalf("reason not kept: %q", got.Status.Message)
			}
		})
	}
}

// AC-C29-2: an infrastructure stop retries the same attempt up to maxInfraRetries (default 2), never consuming an agent
// attempt, and then blocks for a human with the class, the reason and the resuming action.
func TestAC_C29_2_InfrastructureRetriesTheSameAttemptThenBlocks(t *testing.T) {
	scheme := testScheme(t)
	wf := workflowOf("infra", stage("analyze", func(s *factoryv1.StageSpec) { s.AgentRef = &factoryv1.LocalRef{Name: "developer"} }))
	c := testClient(t, scheme, wf, c29Item("item-1", "infra"))
	dp := runtimepkg.NewFake()
	dp.Done = true
	dp.Result = runtimepkg.RunResult{Status: runtimepkg.RunFailed, Message: "sandbox crashed", FailureClass: runtimepkg.FailureInfrastructure}
	rec := record.NewFakeRecorder(20)
	wi, ar := reconcilers(scheme, c, dp)
	wi.Events = rec
	got := drive(t, wi, ar, c, "item-1", reached(factoryv1.WorkItemPhase("Blocked")))

	names := c29RunNames(t, c, "analyze")
	if len(names) != 3 || names[0] != "item-1-analyze-r1" || names[1] != "item-1-analyze-r1-i1" || names[2] != "item-1-analyze-r1-i2" {
		t.Fatalf("runs = %v, want the first attempt and two infrastructure retries of the same attempt", names)
	}
	for _, n := range names {
		if strings.Contains(n, "-r1-a") {
			t.Fatalf("an infrastructure retry consumed an agent attempt: %q", n)
		}
	}
	if got.Status.Phase != factoryv1.WorkItemPhase("Blocked") || !strings.Contains(got.Status.Message, "class human") ||
		!strings.Contains(got.Status.Message, "infrastructure retries used up (2/2)") || !strings.Contains(got.Status.Message, "sandbox crashed") ||
		!strings.Contains(got.Status.Message, "restart stage analyze") {
		t.Fatalf("item = %s %q, want Blocked with class, reason and resuming action", got.Status.Phase, got.Status.Message)
	}
	if got.Status.Recovery == nil || got.Status.Recovery.Used != 2 || len(got.Status.Recovery.History) != 2 ||
		got.Status.Recovery.History[0].Class != factoryv1.FailureClassInfrastructure || got.Status.Recovery.History[0].Action != "infrastructure-retry" ||
		got.Status.Recovery.LastStop == nil || got.Status.Recovery.LastStop.Class != factoryv1.FailureClassHuman {
		t.Fatalf("recovery = %+v", got.Status.Recovery)
	}
}

// AC-C29-3: an agent stop creates the next attempt with an attempt-failure input (what happened, the last summary and
// the step count); when the attempts are used up the item is Blocked (never Failed, never a silent wait).
func TestAC_C29_3_AgentFailureRetriesWithAttemptFailureInput(t *testing.T) {
	budget := int32(10)
	scheme := testScheme(t)
	wf := workflowOf("agent-recover", stage("analyze", func(s *factoryv1.StageSpec) {
		s.Steps = []factoryv1.StageStepSpec{{Name: "research", AgentRef: &factoryv1.LocalRef{Name: "developer"}, Outputs: []string{"research-notes"}}}
		s.Loop = &factoryv1.StageLoopSpec{When: &factoryv1.LoopWhenSpec{Check: "failed"}, MaxAttempts: 1}
	}))
	wf.Spec.Recovery = &factoryv1.RecoverySpec{Budget: &budget}
	c := testClient(t, scheme, wf, artifactTypeResource(t, "research-notes"), c29Item("item-1", "agent-recover"))
	dp := runtimepkg.NewFake()
	dp.Done = true
	dp.Results = map[string]runtimepkg.RunResult{
		"item-1-analyze-research-r1": {Status: runtimepkg.RunFailed, Message: "step budget reached"},
		"item-1-analyze-research-r1-a2": {Status: runtimepkg.RunSucceeded, Outcome: "pass",
			Artifacts: []runtimepkg.Artifact{{Type: "research-notes", Format: "markdown", Content: "# Research\n\nThe findings."}}},
	}
	wi, ar := reconcilers(scheme, c, dp)
	ar.ArtifactTypes = artifactResolver(c)
	mem := transcript.NewMemory()
	for i := 0; i < 2; i++ {
		_ = mem.Observe(context.Background(), "item-1-analyze-research-r1", "model", "{}")
	}
	wi.CheckLogs = mem

	// Run the first attempt to its classified failure, then add the last summary the data plane would report.
	key := types.NamespacedName{Name: "item-1", Namespace: "default"}
	runKey := types.NamespacedName{Name: "item-1-analyze-research-r1", Namespace: "default"}
	if _, err := wi.Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatal(err)
	}
	if _, err := wi.Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if _, err := ar.Reconcile(context.Background(), ctrl.Request{NamespacedName: runKey}); err != nil {
			t.Fatal(err)
		}
	}
	var failed factoryv1.AgentRun
	if err := c.Get(context.Background(), runKey, &failed); err != nil {
		t.Fatal(err)
	}
	failed.Status.Result = &factoryv1.AgentRunResult{Summary: "ran out of steps"}
	if err := c.Status().Update(context.Background(), &failed); err != nil {
		t.Fatal(err)
	}
	if _, err := wi.Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatal(err)
	}

	var a2 factoryv1.AgentRun
	if err := c.Get(context.Background(), types.NamespacedName{Name: "item-1-analyze-research-r1-a2", Namespace: "default"}, &a2); err != nil {
		t.Fatalf("the next attempt was not created: %v", err)
	}
	if a2.Labels[factoryv1.RunAttemptLabel] != "2" {
		t.Fatalf("attempt label = %q, want 2", a2.Labels[factoryv1.RunAttemptLabel])
	}
	hasInput := false
	for _, in := range a2.Spec.Inputs {
		if in == controller.AttemptFailureType {
			hasInput = true
		}
	}
	if !hasInput {
		t.Fatalf("the next attempt has no attempt-failure input: %+v", a2.Spec.Inputs)
	}
	var raw string
	for _, a := range listArtifacts(t, c) {
		if a.Spec.ArtifactTypeRef.Name == controller.AttemptFailureType {
			raw = a.Spec.Content
		}
	}
	if raw == "" {
		t.Fatal("no attempt-failure artifact was recorded")
	}
	var body struct {
		Run, Reason, LastSummary string
		StepCount                int
		FailureClass             string
	}
	if err := json.Unmarshal([]byte(raw), &body); err != nil {
		t.Fatalf("attempt-failure input: %v: %s", err, raw)
	}
	if body.Reason != "step budget reached" || body.LastSummary != "ran out of steps" || body.StepCount != 2 || body.FailureClass != "agent" {
		t.Fatalf("attempt-failure = %+v, want reason, last summary and step count", body)
	}
	// The retry now completes and the item finishes.
	got := drive(t, wi, ar, c, "item-1", reached(factoryv1.WorkItemPhase("Done")))
	if got.Status.Phase != factoryv1.WorkItemPhase("Done") {
		t.Fatalf("item = %s %q, want Done", got.Status.Phase, got.Status.Message)
	}

	// A second stop with the attempt bound used up blocks for a human, never Failed and never a silent wait.
	wf2 := workflowOf("agent-exhausted", stage("analyze", func(s *factoryv1.StageSpec) {
		s.Steps = []factoryv1.StageStepSpec{{Name: "research", AgentRef: &factoryv1.LocalRef{Name: "developer"}}}
		s.Loop = &factoryv1.StageLoopSpec{When: &factoryv1.LoopWhenSpec{Check: "failed"}, MaxAttempts: 1}
	}))
	c2 := testClient(t, scheme, wf2, c29Item("item-1", "agent-exhausted"))
	dp2 := runtimepkg.NewFake()
	dp2.Done = true
	dp2.Result = runtimepkg.RunResult{Status: runtimepkg.RunFailed, Message: "agent gave up"}
	wi2, ar2 := reconcilers(scheme, c2, dp2)
	got = drive(t, wi2, ar2, c2, "item-1", reached(factoryv1.WorkItemPhase("Blocked")))
	if got.Status.Phase != factoryv1.WorkItemPhase("Blocked") || !strings.Contains(got.Status.Message, "attempts used up") ||
		!strings.Contains(got.Status.Message, "agent gave up") || !strings.Contains(got.Status.Message, "retry step research") {
		t.Fatalf("item = %s %q, want Blocked with class, reason and resuming action", got.Status.Phase, got.Status.Message)
	}
	if names := c29RunNames(t, c2, "analyze"); len(names) != 2 {
		t.Fatalf("runs = %v, want the first attempt and one retry", names)
	}
}

const c29UnitsManifest = `{"units":[
 {"id":"u1","title":"First","dependsOn":[],"criteria":["AC-1"],"obligations":[{"id":"o1","description":"it works","checks":["repo-a/unit-tests"]}]},
 {"id":"u4","title":"Independent","dependsOn":["u1"],"criteria":["AC-4"],"obligations":[{"id":"o4","description":"another slice","manual":{"reviewFocus":"review"}}]},
 {"id":"u2","title":"Second","dependsOn":["u1"],"criteria":["AC-2"],"obligations":[{"id":"o2","description":"it still works","checks":["repo-a/unit-tests"]}]},
 {"id":"u3","title":"Third","dependsOn":["u2"],"criteria":["AC-3"],"obligations":[{"id":"o3","description":"docs","manual":{"reviewFocus":"docs"}}]}
]}`

// AC-C29-4: a human Retry of a Unit redoes that Unit and the Units downstream of it; the Units it does not reach keep
// their ready state and are not re-run.
func TestAC_C29_4_UnitRetryRedoesOnlyItAndItsDownstream(t *testing.T) {
	bundle, _ := m4Bundle(t)
	wf := unitsWorkflow("units")
	rig := newM4Rig(t, &checks.FakeExecutor{}, artifactTypeResource(t, "unit-result"), wf,
		itemWithRepos("item-1", "units", "repo-a"), unitsManifestArtifact("item-1", c29UnitsManifest))
	rig.ar.ArtifactTypes = artifactResolver(rig.c)
	results := map[string]runtimepkg.RunResult{
		"item-1-implement-u1-r1": unitRunResult("u1", "o1"),
		"item-1-implement-u4-r1": unitRunResult("u4", "o4"),
		"item-1-implement-u2-r1": {Status: runtimepkg.RunFailed, Message: "agent gave up"},
		// The retried Unit and its downstream Unit run in the fresh round.
		"item-1-implement-u2-r2": unitRunResult("u2", "o2"),
		"item-1-implement-u3-r2": unitRunResult("u3", "o3"),
	}
	rig.ar.Provider = unitsFake(bundle, results)

	got := driveM4(t, rig, "item-1", true, reached(factoryv1.WorkItemPhase("Blocked")))
	if got.Status.Phase != factoryv1.WorkItemPhase("Blocked") || got.Status.Stage != "implement" {
		t.Fatalf("item = %s at %s %q, want Blocked at implement after u2 failed", got.Status.Phase, got.Status.Stage, got.Status.Message)
	}
	item := getItem(t, rig.c, "item-1")
	var u2Run factoryv1.AgentRun
	for _, r := range unitRuns(t, rig, "u2") {
		if r.Name == "item-1-implement-u2-r1" {
			u2Run = r
		}
	}
	base := u2Run.Status.BaseCommit

	item.Spec.Retry = &factoryv1.RetryRequest{ID: "retry-u2", Unit: "u2"}
	if err := rig.c.Update(context.Background(), item); err != nil {
		t.Fatal(err)
	}
	if _, err := rig.wi.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "item-1", Namespace: "default"}}); err != nil {
		t.Fatal(err)
	}
	got = getItem(t, rig.c, "item-1")
	if got.Status.RetryHandled != "retry-u2" || got.Status.Round != 2 || got.Status.CandidateCommit != base {
		t.Fatalf("after retry: handled=%q round=%d candidate=%q (want retry-u2, 2, %q)", got.Status.RetryHandled, got.Status.Round, got.Status.CandidateCommit, base)
	}
	for _, r := range listAgentRuns(t, rig.c) {
		sup := factoryv1.IsSuperseded(r.Labels)
		wantSup := r.Spec.Unit == "u2"
		if r.Labels[factoryv1.RunRoundLabel] == "1" && sup != wantSup {
			t.Fatalf("run %s (unit %s) superseded=%v, want %v", r.Name, r.Spec.Unit, sup, wantSup)
		}
	}

	driveM4(t, rig, "item-1", true, func(wi *factoryv1.WorkItem) bool {
		if wi.Status.Stage != "review" {
			return false
		}
		live := map[string]int{}
		for _, r := range listAgentRuns(t, rig.c) {
			if r.Labels[factoryv1.RunRoundLabel] == "2" && !factoryv1.IsSuperseded(r.Labels) {
				live[r.Spec.Unit]++
			}
		}
		return live["u2"] == 1 && live["u3"] == 1
	})
	counts := map[string]int{}
	for _, r := range listAgentRuns(t, rig.c) {
		if !factoryv1.IsSuperseded(r.Labels) {
			counts[r.Spec.Unit]++
		}
	}
	if counts["u1"] != 1 || counts["u4"] != 1 || counts["u2"] != 1 || counts["u3"] != 1 {
		t.Fatalf("live runs per unit = %v, want u1/u4 kept and u2/u3 each one new live attempt", counts)
	}
	for _, r := range listAgentRuns(t, rig.c) {
		if r.Spec.Unit == "u1" || r.Spec.Unit == "u4" {
			if r.Labels[factoryv1.RunRoundLabel] == "2" {
				t.Fatalf("unit %s was re-run by retrying u2: %s", r.Spec.Unit, r.Name)
			}
		}
	}
}

// AC-C29-5: a human Retry of a failed step redoes only that step; the stage's earlier steps keep their live runs.
func TestAC_C29_5_StepRetryRedoesOnlyThatStep(t *testing.T) {
	scheme := testScheme(t)
	wf := workflowOf("step-retry",
		stage("build", func(s *factoryv1.StageSpec) {
			s.Steps = []factoryv1.StageStepSpec{
				{Name: "a", AgentRef: &factoryv1.LocalRef{Name: "developer"}},
				{Name: "b", AgentRef: &factoryv1.LocalRef{Name: "developer"}},
				{Name: "c", AgentRef: &factoryv1.LocalRef{Name: "developer"}},
			}
		}),
		stage("ship"),
	)
	c := testClient(t, scheme, wf, c29Item("item-1", "step-retry"))
	dp := runtimepkg.NewFake()
	dp.Done = true
	dp.Results = map[string]runtimepkg.RunResult{
		"item-1-build-a-r1": {Status: runtimepkg.RunSucceeded, Outcome: "pass"},
		"item-1-build-b-r1": {Status: runtimepkg.RunSucceeded, Outcome: "pass"},
		"item-1-build-c-r1": {Status: runtimepkg.RunFailed, Message: "agent gave up"},
		"item-1-build-c-r2": {Status: runtimepkg.RunSucceeded, Outcome: "pass"},
	}
	wi, ar := reconcilers(scheme, c, dp)
	got := drive(t, wi, ar, c, "item-1", reached(factoryv1.WorkItemPhase("Blocked")))
	if got.Status.Phase != factoryv1.WorkItemPhase("Blocked") {
		t.Fatalf("item = %s %q, want Blocked on the failed step", got.Status.Phase, got.Status.Message)
	}
	before := getItem(t, c, "item-1")
	before.Spec.Retry = &factoryv1.RetryRequest{ID: "retry-c", Step: "c"}
	if err := c.Update(context.Background(), before); err != nil {
		t.Fatal(err)
	}
	reconcileItem(t, wi, "item-1")
	afterRetry := getItem(t, c, "item-1")
	if afterRetry.Status.RetryHandled != "retry-c" || afterRetry.Status.StartStep != "c" || afterRetry.Status.Round != before.Status.Round+1 {
		t.Fatalf("after retry: handled=%q startStep=%q round=%d", afterRetry.Status.RetryHandled, afterRetry.Status.StartStep, afterRetry.Status.Round)
	}
	for _, r := range listAgentRuns(t, c) {
		sup := factoryv1.IsSuperseded(r.Labels)
		if r.Spec.Step == "a" || r.Spec.Step == "b" {
			if sup {
				t.Fatalf("earlier step %s was superseded by the step retry", r.Spec.Step)
			}
		}
		if r.Spec.Step == "c" && !sup {
			t.Fatalf("failed step c was not superseded")
		}
	}
	got = drive(t, wi, ar, c, "item-1", reached(factoryv1.WorkItemPhase("Done")))
	if got.Status.Phase != factoryv1.WorkItemPhase("Done") {
		t.Fatalf("item = %s %q, want Done after the retried step", got.Status.Phase, got.Status.Message)
	}
	live := map[string]int{}
	for _, r := range listAgentRuns(t, c) {
		if !factoryv1.IsSuperseded(r.Labels) {
			live[r.Spec.Step]++
		}
	}
	if live["a"] != 1 || live["b"] != 1 || live["c"] != 1 {
		t.Fatalf("live runs per step = %v, want a/b kept and c re-run once", live)
	}
}

// AC-C29-6: the retry route writes spec.retry only, UI listener only, validates, and the engine handles it once per id;
// the console's Retry controls post through the same-origin seam.
func TestAC_C29_6_RetryRouteIsHandledOncePerID(t *testing.T) {
	scheme := testScheme(t)
	wf := workflowOf("retry-route",
		stage("build", func(s *factoryv1.StageSpec) {
			s.Steps = []factoryv1.StageStepSpec{
				{Name: "a", AgentRef: &factoryv1.LocalRef{Name: "developer"}},
				{Name: "c", AgentRef: &factoryv1.LocalRef{Name: "developer"}},
			}
		}),
		stage("ship"),
	)
	item := c29Item("item-1", "retry-route")
	item.Status.Stage = "build"
	item.Status.Round = 1
	item.Status.Phase = factoryv1.WorkItemPhase("Blocked")
	c := testClient(t, scheme, wf, item)
	h := &ui.Handler{Client: c, Recorder: transcript.NewMemory(), Namespace: "default", Retry: &retry.Requester{Client: c}}
	base := uiServer(t, h)

	if code, _ := uiGet(t, base, "/api/v1/workitems/item-1/retry"); code != 405 {
		t.Fatalf("GET retry = %d, want 405", code)
	}
	for _, body := range []string{`{}`, `{"unit":"u1","step":"c"}`, `{"step":"ghost"}`} {
		if code, got := uiPostJSON(t, base, "/api/v1/workitems/item-1/retry", body); code != 400 {
			t.Fatalf("POST retry %s = %d: %s, want 400", body, code, got)
		}
	}
	if code, _ := uiPostJSON(t, base, "/api/v1/workitems/ghost/retry", `{"step":"c"}`); code != 404 {
		t.Fatalf("POST retry unknown item = %d, want 404", code)
	}
	unwired := uiServer(t, &ui.Handler{Client: c, Recorder: transcript.NewMemory(), Namespace: "default"})
	if code, _ := uiPostJSON(t, unwired, "/api/v1/workitems/item-1/retry", `{"step":"c"}`); code != 503 {
		t.Fatalf("POST retry with no port = %d, want 503", code)
	}
	code, respBody := uiPostJSON(t, base, "/api/v1/workitems/item-1/retry", `{"step":"c"}`)
	if code != 202 {
		t.Fatalf("POST retry = %d: %s, want 202", code, respBody)
	}
	var res struct {
		ID   string `json:"id"`
		Step string `json:"step"`
	}
	if err := json.Unmarshal(respBody, &res); err != nil || res.ID == "" || res.Step != "c" {
		t.Fatalf("retry response = %s (%v)", respBody, err)
	}
	written := getItem(t, c, "item-1")
	if written.Spec.Retry == nil || written.Spec.Retry.ID != res.ID || written.Spec.Retry.Step != "c" || written.Status.RetryHandled != "" {
		t.Fatalf("spec.retry = %+v handled=%q, want only spec written", written.Spec.Retry, written.Status.RetryHandled)
	}

	wi := &controller.WorkItemReconciler{Client: c, Scheme: scheme}
	reconcileItem(t, wi, "item-1")
	handled := getItem(t, c, "item-1")
	if handled.Status.RetryHandled != res.ID || handled.Status.Round != 2 {
		t.Fatalf("after engine handling: handled=%q round=%d", handled.Status.RetryHandled, handled.Status.Round)
	}
	reconcileItem(t, wi, "item-1")
	again := getItem(t, c, "item-1")
	if again.Status.Round != handled.Status.Round || again.Status.RetryHandled != res.ID {
		t.Fatalf("the same retry id was handled twice: round=%d", again.Status.Round)
	}

	// A Unit retry is validated against the item's manifest.
	uItem := itemOf("item-u", "units")
	uItem.Status.Stage = "implement"
	uItem.Status.Round = 1
	uItem.Status.Phase = factoryv1.WorkItemPhase("Blocked")
	cu := testClient(t, scheme, unitsWorkflow("units"), unitsManifestArtifact("item-u", c30Manifest), uItem)
	hu := &ui.Handler{Client: cu, Recorder: transcript.NewMemory(), Namespace: "default", Retry: &retry.Requester{Client: cu}}
	ubase := uiServer(t, hu)
	if code, _ := uiPostJSON(t, ubase, "/api/v1/workitems/item-u/retry", `{"unit":"ghost"}`); code != 400 {
		t.Fatalf("POST unknown unit = %d, want 400", code)
	}
	if code, body := uiPostJSON(t, ubase, "/api/v1/workitems/item-u/retry", `{"unit":"u1"}`); code != 202 {
		t.Fatalf("POST unit retry = %d: %s, want 202", code, body)
	}
	if got := getItem(t, cu, "item-u"); got.Spec.Retry == nil || got.Spec.Retry.Unit != "u1" {
		t.Fatalf("spec.retry = %+v, want unit u1", got.Spec.Retry)
	}
}

// AC-C29-7: the per-reconcile stall check detects an item waiting on nothing pending, classifies it (missing output as
// agent, missing child as infrastructure), acts, emits a Warning and records the stall the console shows.
func TestAC_C29_7_StallCheckClassifiesAndActs(t *testing.T) {
	setupWaiting := func(t *testing.T, dp *runtimepkg.Fake) (*factoryv1.WorkItem, client.Client, *controller.WorkItemReconciler, *controller.AgentRunReconciler, *record.FakeRecorder, *factoryv1.AgentRun) {
		t.Helper()
		scheme := testScheme(t)
		wf := workflowOf("stall", stage("analyze", func(s *factoryv1.StageSpec) {
			s.AgentRef = &factoryv1.LocalRef{Name: "developer"}
			s.Outputs = []string{"research-notes"}
			s.Loop = &factoryv1.StageLoopSpec{When: &factoryv1.LoopWhenSpec{Check: "failed"}, MaxAttempts: 1}
		}))
		c := testClient(t, scheme, wf, artifactTypeResource(t, "research-notes"), c29Item("item-1", "stall"))
		rec := record.NewFakeRecorder(20)
		wi, ar := reconcilers(scheme, c, dp)
		wi.Events = rec
		ar.ArtifactTypes = artifactResolver(c)
		key := types.NamespacedName{Name: "item-1", Namespace: "default"}
		runKey := types.NamespacedName{Name: "item-1-analyze-r1", Namespace: "default"}
		for i := 0; i < 2; i++ {
			if _, err := wi.Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := ar.Reconcile(context.Background(), ctrl.Request{NamespacedName: runKey}); err != nil {
			t.Fatal(err)
		}
		if _, err := wi.Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
			t.Fatal(err)
		}
		item := getItem(t, c, "item-1")
		if item.Status.Message != "waiting for the agent run" {
			t.Fatalf("item message = %q, want the waiting state before the run ends", item.Status.Message)
		}
		var run factoryv1.AgentRun
		if err := c.Get(context.Background(), runKey, &run); err != nil {
			t.Fatal(err)
		}
		return item, c, wi, ar, rec, &run
	}
	sawWarning := func(t *testing.T, rec *record.FakeRecorder) string {
		t.Helper()
		for {
			select {
			case ev := <-rec.Events:
				if strings.HasPrefix(ev, corev1.EventTypeWarning+" Stalled") {
					return ev
				}
			default:
				t.Fatal("no Stalled Warning event was recorded")
				return ""
			}
		}
	}

	t.Run("missing output is agent", func(t *testing.T) {
		dp := runtimepkg.NewFake()
		dp.Done = false
		results := map[string]runtimepkg.RunResult{}
		dp.Results = results
		item, c, wi, ar, rec, _ := setupWaiting(t, dp)
		// The run ends successfully without its declared output: the item has nothing pending and no open gate.
		dp.Done = true
		results["item-1-analyze-r1"] = runtimepkg.RunResult{Status: runtimepkg.RunSucceeded, Outcome: "pass"}
		if _, err := ar.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "item-1-analyze-r1", Namespace: "default"}}); err != nil {
			t.Fatal(err)
		}
		if _, err := wi.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "item-1", Namespace: "default"}}); err != nil {
			t.Fatal(err)
		}
		sawWarning(t, rec)
		item = getItem(t, c, "item-1")
		if item.Status.Recovery == nil || item.Status.Recovery.Stall == nil || item.Status.Recovery.Stall.Class != factoryv1.FailureClassAgent ||
			!strings.Contains(item.Status.Recovery.Stall.Reason, "missing output") || !strings.Contains(item.Status.Recovery.Stall.Reason, "research-notes") {
			t.Fatalf("stall = %+v, want agent missing output", item.Status.Recovery)
		}
		var a2 factoryv1.AgentRun
		if err := c.Get(context.Background(), types.NamespacedName{Name: "item-1-analyze-r1-a2", Namespace: "default"}, &a2); err != nil {
			t.Fatalf("the stalled attempt was not retried: %v", err)
		}
		retried := false
		for _, in := range a2.Spec.Inputs {
			if in == controller.AttemptFailureType {
				retried = true
			}
		}
		if !retried {
			t.Fatal("the stalled attempt was not retried with an attempt-failure input")
		}
		if !hasArtifact(t, c, controller.AttemptFailureType) {
			t.Fatal("no attempt-failure artifact was recorded")
		}
		// The UI API exposes the stall so the Now strip can show it.
		h := &ui.Handler{Client: c, Recorder: transcript.NewMemory(), Namespace: "default"}
		srv := uiServer(t, h)
		_, body := uiGet(t, srv, "/api/v1/workitems/item-1")
		var detail ui.ItemDetail
		if err := json.Unmarshal(body, &detail); err != nil {
			t.Fatal(err)
		}
		if detail.Recovery == nil || detail.Recovery.Stall == nil || detail.Recovery.Stall.Class != "agent" ||
			!strings.Contains(detail.Recovery.Stall.Reason, "missing output") {
			t.Fatalf("UI recovery = %+v", detail.Recovery)
		}
	})

	t.Run("missing child is infrastructure", func(t *testing.T) {
		dp := runtimepkg.NewFake()
		dp.Done = false
		dp.Results = map[string]runtimepkg.RunResult{}
		item, c, wi, _, rec, run := setupWaiting(t, dp)
		if err := c.Delete(context.Background(), run); err != nil {
			t.Fatal(err)
		}
		if _, err := wi.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "item-1", Namespace: "default"}}); err != nil {
			t.Fatal(err)
		}
		sawWarning(t, rec)
		got := getItem(t, c, "item-1")
		if got.Status.Recovery == nil || got.Status.Recovery.Stall == nil || got.Status.Recovery.Stall.Class != factoryv1.FailureClassInfrastructure ||
			!strings.Contains(got.Status.Recovery.Stall.Reason, "nothing pending") {
			t.Fatalf("stall = %+v, want infrastructure missing child", got.Status.Recovery)
		}
		if got.Status.Round != item.Status.Round {
			t.Fatalf("round = %d, want %d (the missing child is recreated in the same round, retry-same-attempt)", got.Status.Round, item.Status.Round)
		}
		// The missing child is recreated deterministically under the same name in the same round.
		found := false
		for _, r := range listAgentRuns(t, c) {
			if r.Name == "item-1-analyze-r1" && r.Labels[factoryv1.RunRoundLabel] == "1" {
				found = true
			}
		}
		if !found {
			t.Fatal("the missing child was not recreated in the same round")
		}
		// Idempotent: another reconcile creates no duplicate.
		if _, err := wi.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "item-1", Namespace: "default"}}); err != nil {
			t.Fatal(err)
		}
		count := 0
		for _, r := range listAgentRuns(t, c) {
			if r.Name == "item-1-analyze-r1" {
				count++
			}
		}
		if count != 1 {
			t.Fatalf("reconcile created %d runs of the same name, want 1", count)
		}
	})
}

func c29BudgetWorkflow(name string, budget, maxAttempts *int32) *factoryv1.Workflow {
	wf := workflowOf(name, stage("analyze", func(s *factoryv1.StageSpec) {
		s.AgentRef = &factoryv1.LocalRef{Name: "developer"}
		m := int32(20)
		if maxAttempts != nil {
			m = *maxAttempts
		}
		s.Loop = &factoryv1.StageLoopSpec{When: &factoryv1.LoopWhenSpec{Check: "failed"}, MaxAttempts: m}
	}))
	if budget != nil {
		wf.Spec.Recovery = &factoryv1.RecoverySpec{Budget: budget}
	}
	return wf
}

// AC-C29-8: the item recovery budget defaults to 10 (overridable per Workflow) and counts automatic retries and agent
// attempts; when used the item is Blocked with class, reason, action and history.
func TestAC_C29_8_RecoveryBudgetBlocksWithHistory(t *testing.T) {
	for _, tc := range []struct {
		name      string
		budget    *int32
		wantUsed  int
		wantRuns  int
		wantLabel string
	}{
		{"default 10", nil, 10, 11, "recovery budget used up (10/10)"},
		{"workflow override", func() *int32 { b := int32(2); return &b }(), 2, 3, "recovery budget used up (2/2)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scheme := testScheme(t)
			wf := c29BudgetWorkflow("budget", tc.budget, nil)
			c := testClient(t, scheme, wf, c29Item("item-1", "budget"))
			dp := runtimepkg.NewFake()
			dp.Done = true
			dp.Result = runtimepkg.RunResult{Status: runtimepkg.RunFailed, Message: "agent failed"}
			wi, ar := reconcilers(scheme, c, dp)
			got := drive(t, wi, ar, c, "item-1", reached(factoryv1.WorkItemPhase("Blocked")))
			if got.Status.Phase != factoryv1.WorkItemPhase("Blocked") || !strings.Contains(got.Status.Message, "class human") ||
				!strings.Contains(got.Status.Message, tc.wantLabel) || !strings.Contains(got.Status.Message, "history:") ||
				!strings.Contains(got.Status.Message, "agent-attempt") || !strings.Contains(got.Status.Message, "agent failed") {
				t.Fatalf("item = %s %q, want Blocked with class, reason, action and history", got.Status.Phase, got.Status.Message)
			}
			if got.Status.Recovery == nil || int(got.Status.Recovery.Used) != tc.wantUsed || len(got.Status.Recovery.History) != tc.wantUsed {
				t.Fatalf("recovery = %+v, want used/history %d", got.Status.Recovery, tc.wantUsed)
			}
			if names := c29RunNames(t, c, "analyze"); len(names) != tc.wantRuns {
				t.Fatalf("runs = %d (%v), want %d", len(names), names, tc.wantRuns)
			}
		})
	}
}

// AC-C29-9: a local factory start pins the data plane into the data root; editing the working tree afterwards never
// changes the pinned copy a run executes.
func TestAC_C29_9_DataPlaneIsPinnedAtStart(t *testing.T) {
	src := t.TempDir()
	if err := os.MkdirAll(filepath.Join(src, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "runner.ts"), []byte("// v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "src", "host.ts"), []byte("export const host = 1;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	pinned, err := dataplane.Pin(filepath.Join(src, "runner.ts"), root)
	if err != nil {
		t.Fatal(err)
	}
	if pinned != filepath.Join(root, "dataplane", "runner.ts") {
		t.Fatalf("pinned runner = %q, want inside the data root", pinned)
	}
	if got, _ := os.ReadFile(pinned); string(got) != "// v1\n" {
		t.Fatalf("pinned runner = %q, want v1", got)
	}
	if got, _ := os.ReadFile(filepath.Join(root, "dataplane", "src", "host.ts")); !strings.Contains(string(got), "host") {
		t.Fatalf("pinned source was not copied: %q", got)
	}
	// Editing the working tree after startup does not touch the pinned copy.
	if err := os.WriteFile(filepath.Join(src, "runner.ts"), []byte("// v2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(pinned); string(got) != "// v1\n" {
		t.Fatalf("the pinned copy changed with the working tree: %q", got)
	}
	if got, _ := dataplane.Pin("", root); got != "" {
		t.Fatalf("empty runner = %q, want empty", got)
	}
}

// AC-C29-10: a work stop (a failed readiness check) keeps the existing loop behaviour and is recorded in the recovery
// history.
func TestAC_C29_10_WorkLoopIsUnchangedAndRecorded(t *testing.T) {
	exec := &checks.FakeExecutor{Sequence: []checks.Result{{Passed: false, ExitCode: 1, Log: goFailLog}, {Passed: true, ExitCode: 0, Log: "ok"}}}
	rig := retryRig(t, exec, 2)
	got := driveM4(t, rig, "item-1", true, func(wi *factoryv1.WorkItem) bool {
		return len(unitRuns(t, rig, "u2")) > 0
	})
	if got.Status.Phase == factoryv1.WorkItemPhase("Blocked") {
		t.Fatalf("item = %s %q, want the failed check retried by the loop", got.Status.Phase, got.Status.Message)
	}
	u1 := unitRuns(t, rig, "u1")
	if len(u1) != 2 {
		t.Fatalf("u1 runs = %d, want 2 (one check-failed retry)", len(u1))
	}
	var a2 string
	for _, r := range u1 {
		if strings.HasSuffix(r.Name, "-a2") {
			a2 = r.Name
		}
	}
	job, ok := rig.ar.Provider.(*runtimepkg.Fake).Spec("default", "item-1", a2)
	if !ok || a2 == "" {
		t.Fatalf("the check-failed retry %q was not started (%v)", a2, ok)
	}
	found := false
	for _, in := range job.Inputs {
		if in.Type == "check-failures" {
			found = true
		}
	}
	if !found {
		t.Fatalf("the retry has no check-failures input: %+v", job.Inputs)
	}
	if got.Status.Recovery == nil || len(got.Status.Recovery.History) == 0 {
		t.Fatalf("recovery history = %+v, want the check retry recorded", got.Status.Recovery)
	}
	h := got.Status.Recovery.History[0]
	if h.Class != factoryv1.FailureClassWork || h.Action != "check-retry" || !strings.Contains(h.Reason, "repo-a/unit-tests failed") {
		t.Fatalf("recovery history entry = %+v, want work/check-retry with the failure reason", h)
	}
}

// AC-C29-14 / AC-C29-1 (real backend/provider): the bwrap backend classifies an interrupted runner and a bad result as
// infrastructure, carries the data plane's failureClass from result.json, and the provider failure is infrastructure —
// no fake supplies the class.
func TestAC_C29_14_RealBackendAndProviderClassification(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	prov := backend.NewBwrapProvider(root, filepath.Join(root, "runner.ts"), "/usr/bin/node", "", nil)

	// Interrupted (a run directory with no result): infrastructure.
	runDir := filepath.Join(root, "default", "item-int", "run-int")
	if err := os.MkdirAll(runDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(runDir+".uid", []byte("u1"), 0o644); err != nil {
		t.Fatal(err)
	}
	sess, err := prov.Create(ctx, runtimepkg.SessionSpec{Namespace: "default", WorkItem: "item-int"})
	if err != nil {
		t.Fatal(err)
	}
	h, err := sess.StartRun(ctx, runtimepkg.RunSpec{Run: "run-int", RunUID: "u1", MaxSteps: 1, TTLSeconds: 60}, runtimepkg.Secrets{})
	if err != nil {
		t.Fatal(err)
	}
	res, done, err := h.Poll(ctx)
	if err != nil || !done || res.Status != runtimepkg.RunFailed || res.FailureClass != runtimepkg.FailureInfrastructure || !strings.Contains(res.Message, "interrupted") {
		t.Fatalf("interrupted poll = %+v done=%v err=%v, want failed infrastructure", res, done, err)
	}

	// Bad result.json: infrastructure.
	runDir2 := filepath.Join(root, "default", "item-int", "run-bad")
	if err := os.MkdirAll(runDir2, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(runDir2+".uid", []byte("u2"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(runDir2, "result.json"), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	h2, err := sess.StartRun(ctx, runtimepkg.RunSpec{Run: "run-bad", RunUID: "u2", MaxSteps: 1, TTLSeconds: 60}, runtimepkg.Secrets{})
	if err != nil {
		t.Fatal(err)
	}
	res, done, _ = h2.Poll(ctx)
	if !done || res.FailureClass != runtimepkg.FailureInfrastructure || !strings.Contains(res.Message, "bad result") {
		t.Fatalf("bad result poll = %+v, want failed infrastructure", res)
	}

	// The controller records a provider failure from the real result.json (no fake class): infrastructure, and the
	// item retries that same attempt.
	scheme := testScheme(t)
	c := testClient(t, scheme, workflowOf("real-class", stage("analyze", func(s *factoryv1.StageSpec) {
		s.AgentRef = &factoryv1.LocalRef{Name: "developer"}
	})), c29Item("item-1", "real-class"))
	root2 := t.TempDir()
	prov2 := backend.NewBwrapProvider(root2, filepath.Join(root2, "runner.ts"), "/usr/bin/node", "", nil)
	dir := filepath.Join(root2, "default", "item-1", "item-1-analyze-r1")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir+".uid", []byte(""), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "result.json"), []byte(`{"status":"failed","message":"provider returned 503","failureClass":"infrastructure"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	ar := &controller.AgentRunReconciler{Client: c, Scheme: scheme, Provider: prov2}
	wi := &controller.WorkItemReconciler{Client: c, Scheme: scheme}
	key := types.NamespacedName{Name: "item-1", Namespace: "default"}
	if _, err := wi.Reconcile(ctx, ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatal(err)
	}
	if _, err := wi.Reconcile(ctx, ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if _, err := ar.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Name: "item-1-analyze-r1", Namespace: "default"}}); err != nil {
			t.Fatal(err)
		}
	}
	run := getRun(t, c, "item-1-analyze-r1")
	if run.Status.Phase != factoryv1.RunFailed || run.Status.FailureClass != factoryv1.FailureClassInfrastructure || !strings.Contains(run.Status.Message, "provider returned 503") {
		t.Fatalf("run = %s/%s %q, want Failed/infrastructure with the provider message", run.Status.Phase, run.Status.FailureClass, run.Status.Message)
	}
	if _, err := wi.Reconcile(ctx, ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatal(err)
	}
	if names := c29RunNames(t, c, "analyze"); len(names) != 2 || names[1] != "item-1-analyze-r1-i1" {
		t.Fatalf("runs = %v, want the provider failure retried as infrastructure on the same attempt", names)
	}
}

// AC-C29-3/AC-C29-11: an incomplete run never advances as success — even with an earlier-round decided approval — and
// the stall check derives a missing child from the typed wait state, not message text.
func TestAC_C29_11_IncompleteNeverAdvancesPastAStaleGate(t *testing.T) {
	scheme := testScheme(t)
	wf := workflowOf("stale-gate",
		stage("plan", func(s *factoryv1.StageSpec) {
			s.AgentRef = &factoryv1.LocalRef{Name: "planner"}
			s.Outputs = []string{"research-notes"}
			s.Gate = &factoryv1.GateSpec{Type: "human-approval", Approvers: []factoryv1.ApproverSpec{{Role: "tech-lead"}},
				Routes: map[string]factoryv1.GateRoute{"approve": {Next: "ship"}}, OnReject: &factoryv1.GateRoute{Next: "plan"}}
		}),
		stage("ship"),
	)
	c := testClient(t, scheme, wf, artifactTypeResource(t, "research-notes"), c29Item("item-1", "stale-gate"))
	dp := runtimepkg.NewFake()
	dp.Done = true
	dp.Results = map[string]runtimepkg.RunResult{
		"item-1-plan-r1": {Status: runtimepkg.RunSucceeded, Outcome: "pass",
			Artifacts: []runtimepkg.Artifact{{Type: "research-notes", Format: "markdown", Content: "# Research\n\nok"}}},
		// The second visit's planner run records no declared output: incomplete, never a success.
		"item-1-plan-r2": {Status: runtimepkg.RunSucceeded, Outcome: "pass"},
	}
	wi, ar := reconcilers(scheme, c, dp)
	ar.ArtifactTypes = artifactResolver(c)
	got := drive(t, wi, ar, c, "item-1", reached(factoryv1.WorkItemPhase("AwaitingApproval")))
	if got.Status.Phase != factoryv1.WorkItemPhase("AwaitingApproval") {
		t.Fatalf("first visit = %s %q, want the plan gate", got.Status.Phase, got.Status.Message)
	}
	var approval factoryv1.Approval
	for _, a := range listApprovals(t, c) {
		if a.Spec.Stage == "plan" && !factoryv1.IsSuperseded(a.Labels) {
			approval = a
		}
	}
	approval.Spec.Decision = "reject"
	approval.Spec.Comment = "try again"
	if err := c.Update(context.Background(), &approval); err != nil {
		t.Fatal(err)
	}
	// The reject loops back to plan (round 2); its planner run has no output and must Block, not create a gate.
	got = drive(t, wi, ar, c, "item-1", func(i *factoryv1.WorkItem) bool {
		return i.Status.Phase == factoryv1.WorkItemPhase("Blocked") ||
			(i.Status.Stage == "plan" && i.Status.Round >= 2 && i.Status.Phase == factoryv1.WorkItemPhase("AwaitingApproval"))
	})
	if got.Status.Phase != factoryv1.WorkItemPhase("Blocked") || !strings.Contains(got.Status.Message, "research-notes") {
		t.Fatalf("item = %s %q, want Blocked on the missing output, never the gate", got.Status.Phase, got.Status.Message)
	}
	for _, a := range listApprovals(t, c) {
		if strings.HasSuffix(a.Name, "-r2") && !factoryv1.IsSuperseded(a.Labels) {
			t.Fatalf("a second-round approval was created over the incomplete run: %s", a.Name)
		}
	}

	// Typed wait state, not message text: an old "waiting for the code state" message with no typed wait is not a
	// stall, while an earlier-round decided approval does not mask a real missing-child stall.
	scheme2 := testScheme(t)
	wf2 := workflowOf("typed-stall", stage("analyze", func(s *factoryv1.StageSpec) {
		s.AgentRef = &factoryv1.LocalRef{Name: "developer"}
	}))
	item := c29Item("item-1", "typed-stall")
	item.Status.Phase = factoryv1.WorkItemPhase("Running")
	item.Status.Stage = "analyze"
	item.Status.Round = 2
	item.Status.Message = "waiting for the code state"
	oldApproval := &factoryv1.Approval{ObjectMeta: metav1.ObjectMeta{Name: "item-1-analyze-r1", Namespace: "default"},
		Spec: factoryv1.ApprovalSpec{WorkItemRef: factoryv1.LocalRef{Name: "item-1"}, Stage: "analyze", Decision: "reject"}}
	c2 := testClient(t, scheme2, wf2, item, oldApproval)
	rec := record.NewFakeRecorder(20)
	wi2, _ := reconcilers(scheme2, c2, doneFake())
	wi2.Events = rec
	reconcileItem(t, wi2, "item-1")
	got = getItem(t, c2, "item-1")
	if got.Status.Recovery != nil && got.Status.Recovery.Stall != nil {
		t.Fatalf("a message alone caused a false stall: %+v", got.Status.Recovery.Stall)
	}
	select {
	case ev := <-rec.Events:
		if strings.HasPrefix(ev, corev1.EventTypeWarning+" Stalled") {
			t.Fatalf("false Stalled warning for a message-only wait: %q", ev)
		}
	default:
	}
	// Now record a real typed wait with no child (the previous reconcile created one; remove it): the missing agent
	// child is a stall even with the earlier-round decided approval live.
	for _, r := range listAgentRuns(t, c2) {
		if err := c2.Delete(context.Background(), &r); err != nil {
			t.Fatal(err)
		}
	}
	got.Status.Waiting = &factoryv1.WaitState{Kind: "agent", Stage: "analyze", Round: 2, Step: "analyze"}
	if err := c2.Status().Update(context.Background(), got); err != nil {
		t.Fatal(err)
	}
	reconcileItem(t, wi2, "item-1")
	got = getItem(t, c2, "item-1")
	if got.Status.Recovery == nil || got.Status.Recovery.Stall == nil || got.Status.Recovery.Stall.Class != factoryv1.FailureClassInfrastructure {
		t.Fatalf("typed missing-child wait was not stalled: %+v", got.Status.Recovery)
	}
	saw := false
	for len(rec.Events) > 0 {
		if ev := <-rec.Events; strings.HasPrefix(ev, corev1.EventTypeWarning+" Stalled") {
			saw = true
		}
	}
	if !saw {
		t.Fatal("no Stalled warning for the typed missing-child wait")
	}
}

// AC-C29-11: a workspace re-prepare (re-pin) never declares a false stall, and a stall re-entry preserves StartStep
// and UnitRetry (ADR-0178 §3).
func TestAC_C29_11_RePinNoFalseStallAndScopePreserved(t *testing.T) {
	wf := workflowOf("repin", stage("implement", func(s *factoryv1.StageSpec) {
		s.Steps = []factoryv1.StageStepSpec{{Name: "edit", AgentRef: &factoryv1.LocalRef{Name: "developer"}}}
	}))
	rig := newM3Rig(t, wf, itemWithRepos("item-1", "repin", "repo-a"))
	rec := record.NewFakeRecorder(20)
	rig.wi.Events = rec
	driveM3(t, rig, "item-1", func(i *factoryv1.WorkItem) bool { return len(listAgentRuns(t, rig.c)) >= 1 })
	item := getItem(t, rig.c, "item-1")
	item.Spec.Revision = "bbbb"
	if err := rig.c.Update(context.Background(), item); err != nil {
		t.Fatal(err)
	}
	got := driveM3(t, rig, "item-1", func(*factoryv1.WorkItem) bool {
		for _, ws := range listWorkspaces(t, rig.c) {
			if ws.Status.Phase == factoryv1.WorkspaceReady && ws.Status.BaseCommit == "bbbb" {
				return true
			}
		}
		return false
	})
	if got.Status.Recovery != nil && got.Status.Recovery.Stall != nil {
		t.Fatalf("re-pin declared a false stall: %+v", got.Status.Recovery.Stall)
	}
	for len(rec.Events) > 0 {
		if ev := <-rec.Events; strings.HasPrefix(ev, corev1.EventTypeWarning+" Stalled") {
			t.Fatalf("re-pin warned a false stall: %q", ev)
		}
	}

	// A stall keeps the step/unit retry scope and recreates the child in the same round.
	scheme2 := testScheme(t)
	wf2 := workflowOf("scope", stage("build", func(s *factoryv1.StageSpec) {
		s.Steps = []factoryv1.StageStepSpec{{Name: "b", AgentRef: &factoryv1.LocalRef{Name: "developer"}}}
	}))
	item2 := c29Item("item-1", "scope")
	item2.Status.Phase = factoryv1.WorkItemPhase("Running")
	item2.Status.Stage = "build"
	item2.Status.Round = 1
	item2.Status.StartStep = "b"
	item2.Status.UnitRetry = &factoryv1.UnitRetryStatus{Round: 1}
	item2.Status.Waiting = &factoryv1.WaitState{Kind: "step", Stage: "build", Round: 1, Step: "b"}
	c2 := testClient(t, scheme2, wf2, item2)
	rec2 := record.NewFakeRecorder(20)
	wi2, _ := reconcilers(scheme2, c2, doneFake())
	wi2.Events = rec2
	reconcileItem(t, wi2, "item-1")
	got2 := getItem(t, c2, "item-1")
	if got2.Status.Recovery == nil || got2.Status.Recovery.Stall == nil || got2.Status.Recovery.Stall.Class != factoryv1.FailureClassInfrastructure {
		t.Fatalf("missing child was not stalled: %+v", got2.Status.Recovery)
	}
	if got2.Status.Round != 1 || got2.Status.StartStep != "b" || got2.Status.UnitRetry == nil || got2.Status.UnitRetry.Round != 1 {
		t.Fatalf("stall lost the retry scope or moved the round: round=%d startStep=%q unitRetry=%+v", got2.Status.Round, got2.Status.StartStep, got2.Status.UnitRetry)
	}
	foundB := false
	for _, r := range listAgentRuns(t, c2) {
		if r.Spec.Stage == "build" && r.Spec.Step == "b" && r.Labels[factoryv1.RunRoundLabel] == "1" {
			foundB = true
		}
	}
	if !foundB {
		t.Fatal("the missing child was not recreated in the same round")
	}
}

func c29FindingReportType() *factoryv1.ArtifactType {
	return &factoryv1.ArtifactType{
		ObjectMeta: metav1.ObjectMeta{Name: "finding-report", Namespace: "default"},
		Spec:       factoryv1.ArtifactTypeSpec{Format: "markdown", Description: "a review findings report"},
	}
}

// AC-C29-12: a review re-entry's redo set and report survive a human Unit Retry; the independent redo Unit runs again
// and the retried Unit receives the report input.
func TestAC_C29_12_UnitRetryDuringReviewRedoKeepsRedoSetAndReport(t *testing.T) {
	manifest := `{"units":[
 {"id":"u1","title":"One","dependsOn":[],"criteria":["AC-1"],"obligations":[{"id":"o1","description":"works","manual":{"reviewFocus":"review"}}]},
 {"id":"u4","title":"Four","dependsOn":[],"criteria":["AC-4"],"obligations":[{"id":"o4","description":"works","manual":{"reviewFocus":"review"}}]},
 {"id":"u2","title":"Two","dependsOn":["u1"],"criteria":["AC-2"],"obligations":[{"id":"o2","description":"works","manual":{"reviewFocus":"review"}}]}
]}`
	wf := workflowOf("c29-redo",
		stage("implement", func(s *factoryv1.StageSpec) {
			s.AgentRef = &factoryv1.LocalRef{Name: "developer"}
			s.Outputs = []string{"unit-result"}
		}),
		stage("code-review", func(s *factoryv1.StageSpec) {
			s.AgentRef = &factoryv1.LocalRef{Name: "reviewer"}
			s.Outputs = []string{"finding-report"}
			s.Loop = &factoryv1.StageLoopSpec{When: &factoryv1.LoopWhenSpec{Outcome: "changes-requested"}, Goto: "implement", MaxAttempts: 2}
		}),
	)
	wf.Spec.UnitExecution = &factoryv1.UnitExecutionSpec{Stage: "implement"}
	report := `{"findings":[{"severity":"blocking","units":["u1","u4"]}]}`
	dp := runtimepkg.NewFake()
	dp.Done = true
	dp.Results = map[string]runtimepkg.RunResult{
		"item-1-implement-u1-r1": unitRunResult("u1", "o1"),
		"item-1-implement-u4-r1": unitRunResult("u4", "o4"),
		"item-1-implement-u2-r1": unitRunResult("u2", "o2"),
		"item-1-code-review-r2": {Status: runtimepkg.RunSucceeded, Outcome: "changes-requested",
			Artifacts: []runtimepkg.Artifact{{Type: "finding-report", Format: "markdown", Content: report}}},
		// The redo visit fails on u1 before the independent redo Unit u4 runs.
		"item-1-implement-u1-r3": {Status: runtimepkg.RunFailed, Message: "agent gave up"},
		// After the human Retry of u1, the remaining redo Units run in the fresh round.
		"item-1-implement-u1-r4": unitRunResult("u1", "o1"),
		"item-1-implement-u4-r4": unitRunResult("u4", "o4"),
		"item-1-implement-u2-r4": unitRunResult("u2", "o2"),
		"item-1-code-review-r5": {Status: runtimepkg.RunSucceeded, Outcome: "approve",
			Artifacts: []runtimepkg.Artifact{{Type: "finding-report", Format: "markdown", Content: `{"findings":[]}`}}},
	}
	scheme := testScheme(t)
	c := testClient(t, scheme, wf, artifactTypeResource(t, "unit-result"), c29FindingReportType(),
		c29Item("item-1", "c29-redo"), unitsManifestArtifact("item-1", manifest))
	wi, ar := reconcilers(scheme, c, dp)
	ar.ArtifactTypes = artifactResolver(c)
	got := drive(t, wi, ar, c, "item-1", reached(factoryv1.WorkItemPhase("Blocked")))
	if got.Status.Stage != "implement" || got.Status.Round != 3 || !strings.Contains(got.Status.Message, "agent gave up") {
		t.Fatalf("item = %s stage=%s round=%d %q, want Blocked on the redo u1", got.Status.Phase, got.Status.Stage, got.Status.Round, got.Status.Message)
	}
	ur := got.Status.UnitRedo
	if ur == nil || ur.Stage != "implement" || ur.Round != 3 || ur.ReportType != "finding-report" ||
		!strings.Contains(strings.Join(ur.Units, ","), "u1") || !strings.Contains(strings.Join(ur.Units, ","), "u4") {
		t.Fatalf("persisted UnitRedo = %+v, want the review redo set and report", ur)
	}
	if names := c29RunNames(t, c, "implement"); len(names) != 4 {
		t.Fatalf("implement runs before retry = %v, want u1/u4/u2 round 1 plus failed u1 round 3 only", names)
	}

	item := getItem(t, c, "item-1")
	item.Spec.Retry = &factoryv1.RetryRequest{ID: "retry-u1", Unit: "u1"}
	if err := c.Update(context.Background(), item); err != nil {
		t.Fatal(err)
	}
	reconcileItem(t, wi, "item-1")
	got = getItem(t, c, "item-1")
	if got.Status.UnitRedo == nil || got.Status.UnitRedo.Round != 4 || !strings.Contains(strings.Join(got.Status.UnitRedo.Units, ","), "u4") {
		t.Fatalf("after retry UnitRedo = %+v, want the remaining set kept at round 4", got.Status.UnitRedo)
	}
	drive(t, wi, ar, c, "item-1", reached(factoryv1.WorkItemPhase("Done")))
	for _, want := range []string{"item-1-implement-u1-r4", "item-1-implement-u4-r4", "item-1-implement-u2-r4"} {
		var run factoryv1.AgentRun
		if err := c.Get(context.Background(), types.NamespacedName{Name: want, Namespace: "default"}, &run); err != nil {
			t.Fatalf("the redo Unit run %s was not created: %v", want, err)
		}
		if want == "item-1-implement-u1-r4" {
			found := false
			for _, in := range run.Spec.Inputs {
				if in == "finding-report" {
					found = true
				}
			}
			if !found {
				t.Fatalf("retried u1 inputs = %v, want the review report input", run.Spec.Inputs)
			}
		}
	}
}

// AC-C29-12: retrying a Unit that is already ready is refused; Retry during AwaitingApproval is 409; and a Retry
// supersedes the stage's open gates while a newer round's open approval no longer counts as the earlier approval.
func TestAC_C29_12_RetryRefusesReadyUnitAndOpenGates(t *testing.T) {
	// Ready Unit refused.
	scheme := testScheme(t)
	wf := unitsWorkflow("units")
	rig := newM4Rig(t, &checks.FakeExecutor{}, artifactTypeResource(t, "unit-result"), wf,
		itemWithRepos("item-1", "units", "repo-a"), unitsManifestArtifact("item-1", c29UnitsManifest2()))
	rig.ar.ArtifactTypes = artifactResolver(rig.c)
	bundle, _ := m4Bundle(t)
	rig.ar.Provider = unitsFake(bundle, map[string]runtimepkg.RunResult{
		"item-1-implement-u1-r1": unitRunResult("u1", "o1"),
	})
	driveM4(t, rig, "item-1", true, func(wi *factoryv1.WorkItem) bool {
		return wi.Status.Stage == "review"
	})
	item := getItem(t, rig.c, "item-1")
	beforeCandidate := item.Status.CandidateCommit
	item.Status.Stage = "implement"
	item.Status.Round = 1
	item.Status.Phase = factoryv1.WorkItemPhase("Running")
	if err := rig.c.Status().Update(context.Background(), item); err != nil {
		t.Fatal(err)
	}
	// The route also refuses a ready Unit with 409.
	readyBase := uiServer(t, &ui.Handler{Client: rig.c, Recorder: transcript.NewMemory(), Namespace: "default", Retry: &retry.Requester{Client: rig.c}})
	if code, _ := uiPostJSON(t, readyBase, "/api/v1/workitems/item-1/retry", `{"unit":"u1"}`); code != 409 {
		t.Fatalf("POST retry of a ready Unit = %d, want 409", code)
	}
	item = getItem(t, rig.c, "item-1")
	item.Spec.Retry = &factoryv1.RetryRequest{ID: "ready", Unit: "u1"}
	if err := rig.c.Update(context.Background(), item); err != nil {
		t.Fatal(err)
	}
	if _, err := rig.wi.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "item-1", Namespace: "default"}}); err != nil {
		t.Fatal(err)
	}
	got := getItem(t, rig.c, "item-1")
	if got.Status.RetryHandled != "ready" || !strings.Contains(got.Status.Message, "already ready") ||
		got.Status.Round != 1 || got.Status.CandidateCommit != beforeCandidate {
		t.Fatalf("ready retry: %q handled=%q round=%d candidate=%q", got.Status.Message, got.Status.RetryHandled, got.Status.Round, got.Status.CandidateCommit)
	}
	for _, r := range listAgentRuns(t, rig.c) {
		if factoryv1.IsSuperseded(r.Labels) {
			t.Fatalf("ready retry superseded %s", r.Name)
		}
	}

	// Retry during AwaitingApproval is refused with 409 by the requester.
	wfRoute := workflowOf("retry-phase", stage("build", func(s *factoryv1.StageSpec) {
		s.Steps = []factoryv1.StageStepSpec{{Name: "c", AgentRef: &factoryv1.LocalRef{Name: "developer"}}}
		s.Gate = &factoryv1.GateSpec{Type: "human-approval"}
	}))
	item2 := itemOf("item-p", "retry-phase")
	item2.Status.Phase = factoryv1.WorkItemPhase("AwaitingApproval")
	item2.Status.Stage = "build"
	item2.Status.Round = 1
	c2 := testClient(t, scheme, wfRoute, item2)
	base := uiServer(t, &ui.Handler{Client: c2, Recorder: transcript.NewMemory(), Namespace: "default", Retry: &retry.Requester{Client: c2}})
	if code, _ := uiPostJSON(t, base, "/api/v1/workitems/item-p/retry", `{"step":"c"}`); code != 409 {
		t.Fatalf("retry while AwaitingApproval = %d, want 409", code)
	}

	// Retry supersedes the stage's open Approval so it can no longer be decided.
	item3 := itemOf("item-g", "retry-phase")
	item3.Status.Phase = factoryv1.WorkItemPhase("Running")
	item3.Status.Stage = "build"
	item3.Status.Round = 1
	openApproval := &factoryv1.Approval{ObjectMeta: metav1.ObjectMeta{Name: "item-g-build-r1", Namespace: "default"},
		Spec: factoryv1.ApprovalSpec{WorkItemRef: factoryv1.LocalRef{Name: "item-g"}, Stage: "build"}}
	openClarification := &factoryv1.Clarification{ObjectMeta: metav1.ObjectMeta{Name: "item-g-build-ask-r1", Namespace: "default"},
		Spec: factoryv1.ClarificationSpec{WorkItemRef: factoryv1.LocalRef{Name: "item-g"}, Stage: "build", Questions: []string{"which?"}}}
	failedPub := &factoryv1.OutboxMessage{ObjectMeta: metav1.ObjectMeta{Name: "item-g-publish-r1", Namespace: "default",
		OwnerReferences: []metav1.OwnerReference{{APIVersion: factoryv1.GroupVersion.String(), Kind: "WorkItem", Name: "item-g"}}},
		Spec: factoryv1.OutboxMessageSpec{Action: "comment"}}
	failedPub.Status.Phase = factoryv1.OutboxFailed
	c3 := testClient(t, scheme, wfRoute, item3, openApproval, openClarification, failedPub)
	wi3 := &controller.WorkItemReconciler{Client: c3, Scheme: scheme}
	reconcileItem(t, wi3, "item-g")
	item3 = getItem(t, c3, "item-g")
	item3.Spec.Retry = &factoryv1.RetryRequest{ID: "retry-g", Step: "c"}
	if err := c3.Update(context.Background(), item3); err != nil {
		t.Fatal(err)
	}
	reconcileItem(t, wi3, "item-g")
	var ap factoryv1.Approval
	if err := c3.Get(context.Background(), types.NamespacedName{Name: "item-g-build-r1", Namespace: "default"}, &ap); err != nil {
		t.Fatal(err)
	}
	if ap.Labels[factoryv1.RestartSupersededLabel] != "retry-g" {
		t.Fatalf("open approval labels = %v, want superseded by retry-g", ap.Labels)
	}
	var cl factoryv1.Clarification
	if err := c3.Get(context.Background(), types.NamespacedName{Name: "item-g-build-ask-r1", Namespace: "default"}, &cl); err != nil {
		t.Fatal(err)
	}
	if cl.Labels[factoryv1.RestartSupersededLabel] != "retry-g" {
		t.Fatalf("open clarification labels = %v, want superseded by retry-g", cl.Labels)
	}
	var pub factoryv1.OutboxMessage
	if err := c3.Get(context.Background(), types.NamespacedName{Name: "item-g-publish-r1", Namespace: "default"}, &pub); err != nil {
		t.Fatal(err)
	}
	if pub.Labels[factoryv1.RestartSupersededLabel] != "retry-g" {
		t.Fatalf("failed publication labels = %v, want superseded by retry-g", pub.Labels)
	}

	// reviewApproved is round-scoped: a newer open round's approval does not inherit an older approved one, and the
	// engine enqueues the effect once the newest approval itself approves.
	wfPub := workflowOf("pub-round",
		stage("review", func(s *factoryv1.StageSpec) { s.Gate = &factoryv1.GateSpec{Type: "human-approval"} }),
		stage("publish", func(s *factoryv1.StageSpec) {
			s.Publish = &factoryv1.PublishSpec{Effects: []factoryv1.PublishEffectSpec{{Type: "issue", ArtifactRef: "ticket-draft", ReviewStage: "review"}}}
		}),
	)
	item4 := itemOf("item-r", "pub-round")
	item4.Spec.SourceRef = factoryv1.LocalRef{Name: "manual"}
	item4.Status.Phase = factoryv1.WorkItemPhase("Running")
	item4.Status.Stage = "publish"
	item4.Status.Round = 3
	old := &factoryv1.Approval{ObjectMeta: metav1.ObjectMeta{Name: "item-r-review-r1", Namespace: "default"},
		Spec: factoryv1.ApprovalSpec{WorkItemRef: factoryv1.LocalRef{Name: "item-r"}, Stage: "review", Decision: "approve"}}
	cur := &factoryv1.Approval{ObjectMeta: metav1.ObjectMeta{Name: "item-r-review-r2", Namespace: "default"},
		Spec: factoryv1.ApprovalSpec{WorkItemRef: factoryv1.LocalRef{Name: "item-r"}, Stage: "review"}}
	draft := &factoryv1.Artifact{ObjectMeta: metav1.ObjectMeta{Name: "item-r-ticket", Namespace: "default"},
		Spec: factoryv1.ArtifactSpec{WorkItemRef: factoryv1.LocalRef{Name: "item-r"}, ArtifactTypeRef: factoryv1.LocalRef{Name: "ticket-draft"},
			Content: `{"title":"A ticket","body":"the body"}`}}
	c4 := testClient(t, scheme, wfPub, item4, old, cur, draft)
	wi4 := &controller.WorkItemReconciler{Client: c4, Scheme: scheme, Outbox: &outbox.StoreOutbox{Client: c4}}
	reconcileItem(t, wi4, "item-r")
	var msgs factoryv1.OutboxMessageList
	if err := c4.List(context.Background(), &msgs, client.InNamespace("default")); err != nil {
		t.Fatal(err)
	}
	if len(msgs.Items) != 0 {
		t.Fatalf("an older round's approval satisfied reviewApproved: %d outbox message(s)", len(msgs.Items))
	}
	item4 = getItem(t, c4, "item-r")
	item4.Status.Phase = factoryv1.WorkItemPhase("Running")
	item4.Status.Stage = "publish"
	item4.Status.Round = 3
	if err := c4.Status().Update(context.Background(), item4); err != nil {
		t.Fatal(err)
	}
	if err := c4.Get(context.Background(), types.NamespacedName{Name: "item-r-review-r2", Namespace: "default"}, cur); err != nil {
		t.Fatal(err)
	}
	cur.Spec.Decision = "approve"
	if err := c4.Update(context.Background(), cur); err != nil {
		t.Fatal(err)
	}
	reconcileItem(t, wi4, "item-r")
	if err := c4.List(context.Background(), &msgs, client.InNamespace("default")); err != nil {
		t.Fatal(err)
	}
	if len(msgs.Items) != 1 || msgs.Items[0].Spec.Action != "publish-issue" {
		t.Fatalf("outbox = %d, want one publish-issue once the newest approval approved", len(msgs.Items))
	}
}

func c29UnitsManifest2() string {
	return `{"units":[{"id":"u1","title":"Only","dependsOn":[],"criteria":["AC-1"],"obligations":[{"id":"o1","description":"works","manual":{"reviewFocus":"review"}}]}]}`
}

// AC-C29-13: the documented infrastructure exceptions hold: an infrastructure CheckRun blocks without retrying or
// consuming an attempt (ADR-0156), and a Workspace preparation failure still fails the item as a configuration error.
func TestAC_C29_13_InfrastructureExceptions(t *testing.T) {
	// CheckRun infrastructure blocks without a retry (existing ADR-0156 behaviour, recorded as an exception in ADR-0178).
	infra := checks.Result{Passed: false, ExitCode: 127, Log: "gotestsum: not found", ToolFailure: "tool gotestsum could not be provisioned"}
	rig := retryRig(t, &checks.FakeExecutor{Result: &infra}, 3)
	got := driveM4(t, rig, "item-1", true, func(wi *factoryv1.WorkItem) bool { return wi.Status.Phase == "Blocked" })
	if !strings.Contains(got.Status.Message, "infrastructure, no attempt used") || len(unitRuns(t, rig, "u1")) != 1 || len(listCheckRuns(t, rig.c)) != 1 {
		t.Fatalf("infra check: item=%s %q runs=%d checks=%d, want Blocked without a retry", got.Status.Phase, got.Status.Message,
			len(unitRuns(t, rig, "u1")), len(listCheckRuns(t, rig.c)))
	}

	// A failed Workspace is a definition/configuration error: the item still fails (existing AC-M24-12 visibility).
	scheme := testScheme(t)
	wf := workflowOf("ws-exc", stage("implement", func(s *factoryv1.StageSpec) { s.AgentRef = &factoryv1.LocalRef{Name: "developer"} }))
	item := itemWithRepos("item-ws", "ws-exc", "repo-a")
	ws := &factoryv1.Workspace{ObjectMeta: metav1.ObjectMeta{Name: "item-ws-repo-a", Namespace: "default"},
		Spec: factoryv1.WorkspaceSpec{WorkItemRef: factoryv1.LocalRef{Name: "item-ws"}, RepositoryRef: factoryv1.LocalRef{Name: "repo-a"}}}
	ws.Status.Phase = factoryv1.WorkspaceFailed
	ws.Status.Message = "could not fetch the base"
	c := testClient(t, scheme, wf, item, ws)
	wi := &controller.WorkItemReconciler{Client: c, Scheme: scheme}
	if _, err := wi.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "item-ws", Namespace: "default"}}); err != nil {
		t.Fatal(err)
	}
	failed := getItem(t, c, "item-ws")
	if failed.Status.Phase != factoryv1.WorkItemPhase("Failed") || !strings.Contains(failed.Status.Message, "could not fetch the base") {
		t.Fatalf("workspace failure: %s %q, want Failed naming the preparation failure", failed.Status.Phase, failed.Status.Message)
	}
}

type staleRunsClient struct {
	client.Client
	hide bool
}

func (s *staleRunsClient) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	if s.hide {
		if _, ok := list.(*factoryv1.AgentRunList); ok {
			return nil
		}
	}
	return s.Client.List(ctx, list, opts...)
}

// AC-C29-11: an informer lag (the cached client not yet listing the child) never declares a false stall when the
// uncached reader sees the live child.
func TestAC_C29_11_InformerLagNeverFalseStalls(t *testing.T) {
	scheme := testScheme(t)
	wf := workflowOf("lag", stage("analyze", func(s *factoryv1.StageSpec) {
		s.AgentRef = &factoryv1.LocalRef{Name: "developer"}
	}))
	item := c29Item("item-1", "lag")
	item.Status.Phase = factoryv1.WorkItemPhase("Running")
	item.Status.Stage = "analyze"
	item.Status.Round = 1
	item.Status.Waiting = &factoryv1.WaitState{Kind: "agent", Stage: "analyze", Round: 1, Step: "analyze"}
	run := &factoryv1.AgentRun{ObjectMeta: metav1.ObjectMeta{Name: "item-1-analyze-r1", Namespace: "default",
		Labels: map[string]string{factoryv1.RunRoundLabel: "1"}},
		Spec: factoryv1.AgentRunSpec{WorkItemRef: factoryv1.LocalRef{Name: "item-1"}, Stage: "analyze", Step: "analyze"}}
	real := testClient(t, scheme, wf, item, run)
	run.Status.Phase = factoryv1.RunRunning
	if err := real.Status().Update(context.Background(), run); err != nil {
		t.Fatal(err)
	}
	stale := &staleRunsClient{Client: real, hide: true}
	rec := record.NewFakeRecorder(20)
	wi := &controller.WorkItemReconciler{Client: stale, Scheme: scheme, APIReader: real, Events: rec}
	if _, err := wi.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "item-1", Namespace: "default"}}); err != nil {
		t.Fatal(err)
	}
	got := getItem(t, real, "item-1")
	if got.Status.Recovery != nil && got.Status.Recovery.Stall != nil {
		t.Fatalf("informer lag declared a false stall: %+v", got.Status.Recovery.Stall)
	}
	if got.Status.Round != 1 {
		t.Fatalf("round = %d, want 1 (not bumped by a false stall)", got.Status.Round)
	}
	if r := getRun(t, real, "item-1-analyze-r1"); r.Status.Phase != factoryv1.RunRunning {
		t.Fatalf("the live run was disturbed: %s", r.Status.Phase)
	}
	for len(rec.Events) > 0 {
		if ev := <-rec.Events; strings.HasPrefix(ev, corev1.EventTypeWarning+" Stalled") {
			t.Fatalf("informer lag warned a false stall: %q", ev)
		}
	}
}

// AC-C29-12: when a later redo Unit fails and is retried, ready Units outside the retried closure are dropped from the
// persisted redo set and are not re-run in the new round.
func TestAC_C29_12_UnitRetryTrimsReadyRedoUnits(t *testing.T) {
	manifest := `{"units":[
 {"id":"u1","title":"One","dependsOn":[],"criteria":["AC-1"],"obligations":[{"id":"o1","description":"works","manual":{"reviewFocus":"review"}}]},
 {"id":"u4","title":"Four","dependsOn":[],"criteria":["AC-4"],"obligations":[{"id":"o4","description":"works","manual":{"reviewFocus":"review"}}]},
 {"id":"u2","title":"Two","dependsOn":["u1"],"criteria":["AC-2"],"obligations":[{"id":"o2","description":"works","manual":{"reviewFocus":"review"}}]}
]}`
	wf := workflowOf("c29-redo2",
		stage("implement", func(s *factoryv1.StageSpec) {
			s.AgentRef = &factoryv1.LocalRef{Name: "developer"}
			s.Outputs = []string{"unit-result"}
		}),
		stage("code-review", func(s *factoryv1.StageSpec) {
			s.AgentRef = &factoryv1.LocalRef{Name: "reviewer"}
			s.Outputs = []string{"finding-report"}
			s.Loop = &factoryv1.StageLoopSpec{When: &factoryv1.LoopWhenSpec{Outcome: "changes-requested"}, Goto: "implement", MaxAttempts: 2}
		}),
	)
	wf.Spec.UnitExecution = &factoryv1.UnitExecutionSpec{Stage: "implement"}
	report := `{"findings":[{"severity":"blocking","units":["u1","u4"]}]}`
	dp := runtimepkg.NewFake()
	dp.Done = true
	dp.Results = map[string]runtimepkg.RunResult{
		"item-1-implement-u1-r1": unitRunResult("u1", "o1"),
		"item-1-implement-u4-r1": unitRunResult("u4", "o4"),
		"item-1-implement-u2-r1": unitRunResult("u2", "o2"),
		"item-1-code-review-r2": {Status: runtimepkg.RunSucceeded, Outcome: "changes-requested",
			Artifacts: []runtimepkg.Artifact{{Type: "finding-report", Format: "markdown", Content: report}}},
		// In the redo round u1 finishes first, then the later redo Unit u4 fails.
		"item-1-implement-u1-r3": unitRunResult("u1", "o1"),
		"item-1-implement-u4-r3": {Status: runtimepkg.RunFailed, Message: "agent gave up"},
		// After Retry u4, only u4 and the still-pending u2 run in the new round; u1 is not re-run.
		"item-1-implement-u4-r4": unitRunResult("u4", "o4"),
		"item-1-implement-u2-r4": unitRunResult("u2", "o2"),
		"item-1-code-review-r5": {Status: runtimepkg.RunSucceeded, Outcome: "approve",
			Artifacts: []runtimepkg.Artifact{{Type: "finding-report", Format: "markdown", Content: `{"findings":[]}`}}},
	}
	scheme := testScheme(t)
	c := testClient(t, scheme, wf, artifactTypeResource(t, "unit-result"), c29FindingReportType(),
		c29Item("item-1", "c29-redo2"), unitsManifestArtifact("item-1", manifest))
	wi, ar := reconcilers(scheme, c, dp)
	ar.ArtifactTypes = artifactResolver(c)
	got := drive(t, wi, ar, c, "item-1", reached(factoryv1.WorkItemPhase("Blocked")))
	if got.Status.Stage != "implement" || got.Status.Round != 3 || !strings.Contains(got.Status.Message, "agent gave up") {
		t.Fatalf("item = %s stage=%s round=%d %q, want Blocked on redo u4", got.Status.Phase, got.Status.Stage, got.Status.Round, got.Status.Message)
	}
	item := getItem(t, c, "item-1")
	item.Spec.Retry = &factoryv1.RetryRequest{ID: "retry-u4", Unit: "u4"}
	if err := c.Update(context.Background(), item); err != nil {
		t.Fatal(err)
	}
	reconcileItem(t, wi, "item-1")
	got = getItem(t, c, "item-1")
	if got.Status.UnitRedo == nil {
		t.Fatal("UnitRedo was dropped by the retry")
	}
	if strings.Contains(","+strings.Join(got.Status.UnitRedo.Units, ",")+",", ",u1,") {
		t.Fatalf("UnitRedo = %v, want the ready u1 dropped outside the retried closure", got.Status.UnitRedo.Units)
	}
	if !strings.Contains(","+strings.Join(got.Status.UnitRedo.Units, ",")+",", ",u4,") ||
		!strings.Contains(","+strings.Join(got.Status.UnitRedo.Units, ",")+",", ",u2,") {
		t.Fatalf("UnitRedo = %v, want u4 (retried) and u2 (still pending)", got.Status.UnitRedo.Units)
	}
	drive(t, wi, ar, c, "item-1", reached(factoryv1.WorkItemPhase("Done")))
	for _, r := range listAgentRuns(t, c) {
		if r.Spec.Unit == "u1" && r.Labels[factoryv1.RunRoundLabel] == "4" {
			t.Fatalf("ready u1 outside the retried closure was re-run: %s", r.Name)
		}
	}
	for _, want := range []string{"item-1-implement-u4-r4", "item-1-implement-u2-r4"} {
		if err := c.Get(context.Background(), types.NamespacedName{Name: want, Namespace: "default"}, &factoryv1.AgentRun{}); err != nil {
			t.Fatalf("expected run %s: %v", want, err)
		}
	}
}
