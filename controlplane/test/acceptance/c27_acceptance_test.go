// Acceptance tests for signal versions (C27, ADR-0175): the item's signal follows its intent — a changed intent gets a
// new, immutable version that the next run reads; nothing restarts; older versions stay as history.
// Registry: acceptance/criteria.yaml (ADR-0100).
package acceptance

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/agent"
	runtimepkg "github.com/ron96g/beltwise/controlplane/internal/runtime"
	"github.com/ron96g/beltwise/controlplane/internal/ui"
)

type clientReader = client.Client

// signals returns the item's signal versions by name.
func signals(t *testing.T, c clientReader, item string) map[string]factoryv1.Artifact {
	t.Helper()
	out := map[string]factoryv1.Artifact{}
	for _, a := range listArtifacts(t, c) {
		if a.Spec.ArtifactTypeRef.Name == "signal" && a.Spec.WorkItemRef.Name == item {
			out[a.Name] = a
		}
	}
	return out
}

func liveSignal(t *testing.T, c clientReader, item string) factoryv1.Artifact {
	t.Helper()
	var live []factoryv1.Artifact
	for _, a := range signals(t, c, item) {
		if !factoryv1.IsSuperseded(a.Labels) {
			live = append(live, a)
		}
	}
	if len(live) != 1 {
		t.Fatalf("live signal versions = %d, want exactly 1", len(live))
	}
	return live[0]
}

func setDescription(t *testing.T, c clientReader, name, description string) {
	t.Helper()
	item := getItem(t, c, name)
	item.Spec.Description = description
	if err := c.Update(context.Background(), item); err != nil {
		t.Fatal(err)
	}
}

// AC-C27-1: a changed description creates a new version the next run receives.
func TestAC_C27_1_ChangedIntentCreatesAVersionTheNextRunReads(t *testing.T) { intentChangeScenario(t) }

// AC-C27-3: a changed intent restarts nothing — the first run keeps what it read, the item does not move, and the old
// version stays readable but is never delivered again (asserted within the shared scenario).
func TestAC_C27_3_AChangedIntentRestartsNothing(t *testing.T) { intentChangeScenario(t) }

func intentChangeScenario(t *testing.T) {
	scheme := testScheme(t)
	workflow := workflowOf("intent",
		stage("plan", func(s *factoryv1.StageSpec) {
			s.AgentRef = &factoryv1.LocalRef{Name: "planner"}
			s.Inputs = []string{"signal"}
			s.Gate = &factoryv1.GateSpec{Type: "human-approval", Routes: map[string]factoryv1.GateRoute{"approve": {Next: "build"}}}
		}),
		stage("build", func(s *factoryv1.StageSpec) {
			s.AgentRef = &factoryv1.LocalRef{Name: "planner"}
			s.Inputs = []string{"signal"}
		}),
	)
	item := itemOf("item-1", "intent")
	item.Spec.Description = "Original description."
	c := testClient(t, scheme, artifactTypeResource(t, "signal"), workflow, item, stepAgent("planner", "planner body", "reasoning"))
	dp := runtimepkg.NewFake()
	dp.Done = true
	dp.Result = runtimepkg.RunResult{Status: runtimepkg.RunSucceeded}
	wi, ar := reconcilers(scheme, c, dp)
	ar.Agents = &agent.K8sResolver{Client: c, Namespace: "default"}

	before := drive(t, wi, ar, c, "item-1", reached(factoryv1.WorkItemPhase("AwaitingApproval")))
	if got := getRun(t, c, "item-1-plan-r1").Status.InputArtifacts; len(got) != 1 || got[0] != "item-1-signal" {
		t.Fatalf("plan run inputArtifacts = %v, want [item-1-signal]", got)
	}
	old := liveSignal(t, c, "item-1")

	setDescription(t, c, "item-1", "Rewritten description.")
	reconcileItem(t, wi, "item-1")

	live := liveSignal(t, c, "item-1")
	if !strings.HasPrefix(live.Name, "item-1-signal-") || !strings.Contains(live.Spec.Content, "Rewritten description.") {
		t.Fatalf("live signal = %s:\n%s", live.Name, live.Spec.Content)
	}
	if _, ok := live.Annotations["factory.ai-dlc.io/item-generation"]; !ok {
		t.Fatalf("the version does not record the item generation: %v", live.Annotations)
	}
	if len(live.OwnerReferences) != 1 || live.OwnerReferences[0].Name != "item-1" {
		t.Fatalf("the version is not owned by the item: %+v", live.OwnerReferences)
	}
	// AC-C27-3: the old version is history — same content, readable by name, superseded.
	prev := signals(t, c, "item-1")["item-1-signal"]
	if prev.Spec.Content != old.Spec.Content || !factoryv1.IsSuperseded(prev.Labels) {
		t.Fatalf("the old version changed or is still live: %+v", prev)
	}
	// AC-C27-3: nothing restarts — the item stays where it was and the plan run keeps what it read.
	after := getItem(t, c, "item-1")
	if after.Status.Phase != before.Status.Phase || after.Status.Stage != before.Status.Stage || after.Status.Round != before.Status.Round {
		t.Fatalf("the item moved: before %+v, after %+v", before.Status, after.Status)
	}
	if got := getRun(t, c, "item-1-plan-r1").Status.InputArtifacts; got[0] != "item-1-signal" {
		t.Fatalf("the plan run's recorded input changed: %v", got)
	}
	if spec, _ := dp.Spec("default", "item-1", "item-1-plan-r1"); !strings.Contains(spec.Inputs[0].Content, "Original description.") {
		t.Fatalf("the started run's delivered signal changed: %q", spec.Inputs[0].Content)
	}

	approvals := listApprovals(t, c)
	approvals[0].Spec.Decision = "approve"
	if err := c.Update(context.Background(), &approvals[0]); err != nil {
		t.Fatal(err)
	}
	drive(t, wi, ar, c, "item-1", reached(factoryv1.WorkItemPhase("Done")))

	// The next run reads the new version, never the old one.
	var buildRun string
	for _, r := range listAgentRuns(t, c) {
		if r.Spec.Stage == "build" {
			buildRun = r.Name
		}
	}
	spec, ok := dp.Spec("default", "item-1", buildRun)
	if !ok || len(spec.Inputs) != 1 || !strings.Contains(spec.Inputs[0].Content, "Rewritten description.") ||
		strings.Contains(spec.Inputs[0].Content, "Original description.") {
		t.Fatalf("build run %q inputs = %+v, want the new signal only", buildRun, spec.Inputs)
	}
	if got := getRun(t, c, buildRun).Status.InputArtifacts; len(got) != 1 || got[0] != live.Name {
		t.Fatalf("build run inputArtifacts = %v, want [%s]", got, live.Name)
	}
}

// AC-C27-2: an unchanged reconcile creates and changes nothing; a change back reuses the earlier version.
func TestAC_C27_2_UnchangedIntentCreatesNothingAndAChangeBackReuses(t *testing.T) {
	scheme := testScheme(t)
	item := itemOf("item-1", "wf")
	item.Spec.Description = "A"
	c := testClient(t, scheme, workflowOf("wf", stage("a", func(s *factoryv1.StageSpec) {
		s.Gate = &factoryv1.GateSpec{Type: "human-approval"}
	})), item)
	wi, _ := reconcilers(scheme, c, runtimepkg.NewFake())

	reconcileItem(t, wi, "item-1")
	first := signals(t, c, "item-1")
	for i := 0; i < 3; i++ {
		reconcileItem(t, wi, "item-1")
	}
	again := signals(t, c, "item-1")
	if len(again) != 1 || again["item-1-signal"].ResourceVersion != first["item-1-signal"].ResourceVersion {
		t.Fatalf("an unchanged reconcile touched the signal: %d versions", len(again))
	}

	setDescription(t, c, "item-1", "B")
	reconcileItem(t, wi, "item-1")
	setDescription(t, c, "item-1", "A")
	reconcileItem(t, wi, "item-1")
	reconcileItem(t, wi, "item-1")
	if all := signals(t, c, "item-1"); len(all) != 2 {
		t.Fatalf("versions = %d, want 2 (A reused, B)", len(all))
	}
	if live := liveSignal(t, c, "item-1"); live.Name != "item-1-signal" {
		t.Fatalf("live = %s, want the reused item-1-signal", live.Name)
	}
}

// AC-C27-4: a stale signal created before C27 heals on the next reconcile; a restart never resurrects it.
func TestAC_C27_4_StaleSignalHealsAndRestartDoesNotResurrect(t *testing.T) {
	scheme := testScheme(t)
	item := itemOf("item-1", "wf")
	item.Spec.Description = "Current description."
	stale := artifactOf("item-1", "item-1-signal", "signal", "# old\n\nStale description.\n")
	stale.Spec.Stage = "signal"
	stale.OwnerReferences = ownedByItem("item-1")
	c := testClient(t, scheme, workflowOf("wf", stage("a"), stage("b")), item, stale)
	wi, _ := reconcilers(scheme, c, runtimepkg.NewFake())

	reconcileItem(t, wi, "item-1")
	live := liveSignal(t, c, "item-1")
	if live.Name == "item-1-signal" || !strings.Contains(live.Spec.Content, "Current description.") {
		t.Fatalf("the stale signal did not heal: live %s", live.Name)
	}
	if s := signals(t, c, "item-1")["item-1-signal"]; !factoryv1.IsSuperseded(s.Labels) || !strings.Contains(s.Spec.Content, "Stale") {
		t.Fatalf("the stale version is not kept as history: %+v", s)
	}

	requestRestart(t, c, "item-1", "r1", "a")
	for i := 0; i < 3; i++ {
		reconcileItem(t, wi, "item-1")
	}
	if got := liveSignal(t, c, "item-1"); got.Name != live.Name {
		t.Fatalf("a restart changed the live signal to %s", got.Name)
	}
}

// AC-C27-5: the UI API derives intentChanged on a stage whose live run read an older signal version.
func TestAC_C27_5_UIMarksAStageThatReadAnOlderIntent(t *testing.T) {
	old := artifactOf("item-1", "item-1-signal", "signal", "# old\n")
	old.Spec.Stage = "signal"
	old.Labels = map[string]string{factoryv1.ArtifactSupersededLabel: "true"}
	current := artifactOf("item-1", "item-1-signal-abc", "signal", "# new\n")
	current.Spec.Stage = "signal"
	stale := agentRun("item-1-plan-r1")
	stale.Spec.WorkItemRef = factoryv1.LocalRef{Name: "item-1"}
	stale.Spec.Stage = "plan"
	stale.Status.Phase = factoryv1.RunSucceeded
	stale.Status.InputArtifacts = []string{"item-1-signal"}
	fresh := agentRun("item-1-build-r2")
	fresh.Spec.WorkItemRef = factoryv1.LocalRef{Name: "item-1"}
	fresh.Spec.Stage = "build"
	fresh.Status.Phase = factoryv1.RunSucceeded
	fresh.Status.InputArtifacts = []string{"item-1-signal-abc"}
	item := itemOf("item-1", "wf")
	c := testClient(t, testScheme(t), workflowOf("wf", stage("plan"), stage("build")), item, old, current, stale, fresh)

	base := uiServer(t, &ui.Handler{Client: c, Namespace: "default"})
	_, out := uiGet(t, base, "/api/v1/workitems/item-1")
	var d ui.ItemDetail
	if err := json.Unmarshal(out, &d); err != nil {
		t.Fatal(err)
	}
	marked := map[string]bool{}
	for _, s := range d.Stages {
		marked[s.Name] = s.IntentChanged
	}
	if !marked["plan"] || marked["build"] {
		t.Fatalf("intentChanged = %v, want plan only", marked)
	}
	if len(d.SignalVersions) != 2 {
		t.Fatalf("signalVersions = %v, want both versions", d.SignalVersions)
	}
}

// AC-C27-6: a restart-superseded version whose content-addressed name matches the current intent is never revived:
// the existing live version stays the one live signal, and repeated reconciles change nothing.
func TestAC_C27_6_RestartSupersededVersionIsNeverRevived(t *testing.T) {
	scheme := testScheme(t)
	item := itemOf("item-1", "wf")
	item.Spec.Description = "B"
	c := testClient(t, scheme, workflowOf("wf", stage("a", func(s *factoryv1.StageSpec) {
		s.Gate = &factoryv1.GateSpec{Type: "human-approval"}
	})), item)
	wi, _ := reconcilers(scheme, c, runtimepkg.NewFake())

	setDescription(t, c, "item-1", "A")
	reconcileItem(t, wi, "item-1") // item-1-signal = A, live
	setDescription(t, c, "item-1", "B")
	reconcileItem(t, wi, "item-1") // item-1-signal-<hash(B)> live
	retired := liveSignal(t, c, "item-1")
	retired.Labels = map[string]string{}
	retired.Labels[factoryv1.RestartSupersededLabel] = "r1"
	if err := c.Update(context.Background(), &retired); err != nil {
		t.Fatal(err)
	}
	setDescription(t, c, "item-1", "A")
	reconcileItem(t, wi, "item-1") // item-1-signal revived (it was only ArtifactSuperseded)
	setDescription(t, c, "item-1", "B")

	var rv string
	for i := 0; i < 3; i++ {
		reconcileItem(t, wi, "item-1")
		live := liveSignal(t, c, "item-1") // exactly one live, every time
		if live.Name != "item-1-signal" {
			t.Fatalf("live = %s, want item-1-signal kept (the hash version is restart-superseded)", live.Name)
		}
		if i > 0 && live.ResourceVersion != rv {
			t.Fatal("a repeated reconcile changed the live signal")
		}
		rv = live.ResourceVersion
	}
	if got := signals(t, c, "item-1")[retired.Name]; got.Labels[factoryv1.RestartSupersededLabel] != "r1" {
		t.Fatalf("the restart-superseded version was revived: %v", got.Labels)
	}
	if n := len(signals(t, c, "item-1")); n != 2 {
		t.Fatalf("versions = %d, want 2", n)
	}
}
