// Acceptance tests for M27 — restart from a step (ADR-0138).
// Registry: acceptance/criteria.yaml (ADR-0100).
package acceptance

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"k8s.io/client-go/tools/record"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/controller"
	"github.com/ron96g/beltwise/controlplane/internal/restart"
	runtimepkg "github.com/ron96g/beltwise/controlplane/internal/runtime"
	"github.com/ron96g/beltwise/controlplane/internal/transcript"
	"github.com/ron96g/beltwise/controlplane/internal/ui"
)

// analyzeWorkflow: analyze (research → explain → review, artifact-mediated) → verdict (human gate) → publish.
func analyzeWorkflow() *factoryv1.Workflow {
	return workflowOf("steps-wf",
		stage("analyze", func(s *factoryv1.StageSpec) {
			s.Steps = []factoryv1.StageStepSpec{
				{Name: "research", AgentRef: &factoryv1.LocalRef{Name: "code-researcher"}, Outputs: []string{"research-notes"}},
				{Name: "explain", AgentRef: &factoryv1.LocalRef{Name: "code-researcher"}, Inputs: []string{"research-notes"}, Outputs: []string{"pr-explanation"}},
				{Name: "review", AgentRef: &factoryv1.LocalRef{Name: "reviewer"}, Inputs: []string{"research-notes", "pr-explanation"}},
			}
		}),
		stage("verdict", func(s *factoryv1.StageSpec) {
			s.Gate = &factoryv1.GateSpec{Type: "human-approval", Routes: map[string]factoryv1.GateRoute{"approve": {Next: "publish"}}}
		}),
		stage("publish"),
	)
}

type stepRig struct {
	c     client.Client
	wi    *controller.WorkItemReconciler
	ar    *controller.AgentRunReconciler
	dp    *runtimepkg.Fake
	drive func(func(*factoryv1.WorkItem) bool) *factoryv1.WorkItem
}

func newStepRig(t *testing.T) *stepRig {
	t.Helper()
	return newStepRigFor(t, "item-s")
}

// newStepRigFor is newStepRig for an item with the given name (e.g. a long, realistic one).
func newStepRigFor(t *testing.T, itemName string) *stepRig {
	t.Helper()
	scheme := testScheme(t)
	c := testClient(t, scheme, analyzeWorkflow(), itemOf(itemName, "steps-wf"),
		artifactTypeResource(t, "research-notes"), artifactTypeResource(t, "pr-explanation"))
	dp := doneFake()
	dp.Result.Artifacts = []runtimepkg.Artifact{
		{Type: "research-notes", Format: "markdown", Content: "# Notes"},
		{Type: "pr-explanation", Format: "markdown", Content: "# Explanation"},
	}
	wi, ar := reconcilers(scheme, c, dp)
	ar.ArtifactTypes = artifactResolver(c)
	wi.Events = record.NewFakeRecorder(20)
	rig := &stepRig{c: c, wi: wi, ar: ar, dp: dp}
	rig.drive = func(stop func(*factoryv1.WorkItem) bool) *factoryv1.WorkItem {
		return drive(t, wi, ar, c, itemName, stop)
	}
	return rig
}

func atVerdict(i *factoryv1.WorkItem) bool {
	return i.Status.Stage == "verdict" && i.Status.Phase == "AwaitingApproval"
}

func stepRuns(t *testing.T, c client.Client, step string) []factoryv1.AgentRun {
	t.Helper()
	var out []factoryv1.AgentRun
	for _, r := range listAgentRuns(t, c) {
		if r.Spec.Step == step {
			out = append(out, r)
		}
	}
	return out
}

// AC-M27-1: a step restart keeps the stage's earlier steps (live, not re-run), supersedes the chosen and later steps
// and every later stage, re-runs the chosen step with the kept artifacts as inputs, and is handled exactly once.
func TestAC_M27_1_RestartFromAStep(t *testing.T) {
	rig := newStepRig(t)
	rig.drive(atVerdict)
	research := stepRuns(t, rig.c, "research")
	if len(research) != 1 {
		t.Fatalf("research runs = %d", len(research))
	}

	requestStepRestart(t, rig.c, "r1", "analyze", "explain")
	reconcileItem(t, rig.wi, "item-s")
	got := getItem(t, rig.c, "item-s")
	if got.Status.Stage != "analyze" || got.Status.StartStep != "explain" || got.Status.RestartHandled != "r1" {
		t.Fatalf("after restart: %+v", got.Status)
	}
	round := got.Status.Round
	reconcileItem(t, rig.wi, "item-s") // same id: no second restart
	if r := getItem(t, rig.c, "item-s").Status.Round; r != round {
		t.Fatalf("restart handled twice: round %d → %d", round, r)
	}

	// Superseding: the research run and its notes stay live; explain/review runs, the explanation and the verdict's
	// open approval are superseded.
	for _, run := range listAgentRuns(t, rig.c) {
		if run.Labels[factoryv1.RunRoundLabel] == strconv.Itoa(int(round)) {
			continue // the fresh attempt the engine started after the restart
		}
		want := run.Spec.Step != "research"
		if factoryv1.IsSuperseded(run.Labels) != want {
			t.Fatalf("run %s superseded=%v, want %v", run.Name, !want, want)
		}
	}
	for _, a := range listArtifacts(t, rig.c) {
		want := a.Spec.ArtifactTypeRef.Name == "pr-explanation"
		if a.Spec.ArtifactTypeRef.Name == "signal" || strings.HasSuffix(a.Spec.ProducedBy.Name, "-r"+strconv.Itoa(int(round))) {
			continue
		}
		if factoryv1.IsSuperseded(a.Labels) != want {
			t.Fatalf("artifact %s superseded=%v, want %v", a.Name, !want, want)
		}
	}
	for _, a := range listApprovals(t, rig.c) {
		if !factoryv1.IsSuperseded(a.Labels) {
			t.Fatalf("the verdict's open approval %s was not superseded", a.Name)
		}
	}

	rig.drive(atVerdict)
	if n := len(stepRuns(t, rig.c, "research")); n != 1 {
		t.Fatalf("the kept research step was re-run (%d runs)", n)
	}
	var explain string
	for _, r := range stepRuns(t, rig.c, "explain") {
		if !factoryv1.IsSuperseded(r.Labels) {
			explain = r.Name
		}
	}
	if explain == "" || !strings.HasSuffix(explain, "-r"+strconv.Itoa(int(round))) {
		t.Fatalf("no fresh explain run at round %d (%q)", round, explain)
	}
	spec, _ := rig.dp.Spec("default", "item-s", explain)
	delivered := false
	for _, in := range spec.Inputs {
		if in.Type == "research-notes" && strings.Contains(in.Content, "# Notes") {
			delivered = true
		}
	}
	if !delivered {
		t.Fatalf("the re-run explain step did not get the kept research notes: %+v", spec.Inputs)
	}
	if n := len(stepRuns(t, rig.c, "review")); n != 2 {
		t.Fatalf("review runs = %d, want 2 (superseded + fresh)", n)
	}
	if s := getItem(t, rig.c, "item-s").Status.StartStep; s != "" {
		t.Fatalf("startStep left set after leaving the stage: %q", s)
	}
}

// AC-M27-2: an unknown step is a Warning event, handled with no change; the first step, or a step-less stage, is a
// plain stage restart.
func TestAC_M27_2_UnknownStepAndPlainRestart(t *testing.T) {
	rig := newStepRig(t)
	rig.drive(atVerdict)
	before := getItem(t, rig.c, "item-s").Status
	requestStepRestart(t, rig.c, "bad", "analyze", "nope")
	reconcileItem(t, rig.wi, "item-s")
	got := getItem(t, rig.c, "item-s").Status
	if got.RestartHandled != "bad" || got.Round != before.Round || got.Stage != before.Stage {
		t.Fatalf("unknown step changed the item: %+v", got)
	}
	ev := <-rig.wi.Events.(*record.FakeRecorder).Events
	if !strings.Contains(ev, "RestartIgnored") || !strings.Contains(ev, "nope") {
		t.Fatalf("event = %q", ev)
	}

	requestStepRestart(t, rig.c, "first", "analyze", "research")
	reconcileItem(t, rig.wi, "item-s")
	if got := getItem(t, rig.c, "item-s"); got.Status.StartStep != "" || got.Status.Stage != "analyze" {
		t.Fatalf("first-step restart = %+v, want a plain stage restart", got.Status)
	}
	for _, run := range listAgentRuns(t, rig.c) {
		if !factoryv1.IsSuperseded(run.Labels) {
			t.Fatalf("a first-step restart kept run %s", run.Name)
		}
	}
}

// AC-M27-3: the restart route accepts {stage, step}, validates the step against the compiled workflow (400 for an
// unknown step or a step without a stage) and writes spec.restart.step.
func TestAC_M27_3_RestartRouteWithStep(t *testing.T) {
	scheme := testScheme(t)
	c := testClient(t, scheme, analyzeWorkflow(), itemOf("item-s", "steps-wf"))
	base := uiServer(t, &ui.Handler{Client: c, Recorder: transcript.NewMemory(), Namespace: "default", Restart: &restart.Requester{Client: c}})
	if code, out := uiPostJSON(t, base, "/api/v1/workitems/item-s/restart", `{"stage":"analyze","step":"explain"}`); code != http.StatusAccepted {
		t.Fatalf("step restart = %d: %s", code, out)
	}
	if r := getItem(t, c, "item-s").Spec.Restart; r == nil || r.Stage != "analyze" || r.Step != "explain" {
		t.Fatalf("spec.restart = %+v", r)
	}
	for body, want := range map[string]int{
		`{"stage":"analyze","step":"nope"}`: http.StatusBadRequest,
		`{"step":"explain"}`:                http.StatusBadRequest,
		`{"stage":"verdict","step":"x"}`:    http.StatusBadRequest,
	} {
		if code, out := uiPostJSON(t, base, "/api/v1/workitems/item-s/restart", body); code != want {
			t.Fatalf("%s = %d (%s), want %d", body, code, out, want)
		}
	}
	// The API server refuses a step without a stage too (CRD rule).
	dc := definitionClient(t)
	item := itemOf("step-no-stage", "steps-wf")
	item.Spec.Restart = &factoryv1.RestartRequest{ID: "x", Step: "explain"}
	if err := dc.Create(context.Background(), item); err == nil {
		t.Fatalf("the API server accepted restart.step without restart.stage")
	}
}

func requestStepRestart(t *testing.T, c client.Client, id, stage, step string) {
	t.Helper()
	item := getItem(t, c, "item-s")
	item.Spec.Restart = &factoryv1.RestartRequest{ID: id, Stage: stage, Step: step}
	if err := c.Update(context.Background(), item); err != nil {
		t.Fatal(err)
	}
}
