// Acceptance tests for the M24 review fixes (ADR-0133): a superseded in-flight run, a transient restart error, and a
// re-created item whose run must execute fresh.
// Registry: acceptance/criteria.yaml (ADR-0100).
package acceptance

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/artifact"
	"github.com/ron96g/beltwise/controlplane/internal/backend"
	"github.com/ron96g/beltwise/controlplane/internal/controller"
	"github.com/ron96g/beltwise/controlplane/internal/ingest"
	runtimepkg "github.com/ron96g/beltwise/controlplane/internal/runtime"
	"github.com/ron96g/beltwise/controlplane/internal/transcript"
)

// AC-M24-17: a run a restart superseded while in flight is stopped (Failed, reason Superseded), an artifact it still
// delivers is recorded as superseded, and the engine ignores it — the item continues with a fresh run.
func TestAC_M24_17_SupersededInFlightRunIsIgnored(t *testing.T) {
	scheme := testScheme(t)
	c := testClient(t, scheme, restartWorkflow(), itemOf("item-r", "restartable"))
	wi, ar := reconcilers(scheme, c, doneFake())
	drive(t, wi, ar, c, "item-r", reached("AwaitingApproval"))
	approveOpen(t, c, "plan")
	// Reach build with its run created but not yet reconciled by the data plane (in flight).
	for i := 0; i < 5 && getItem(t, c, "item-r").Status.Stage != "build"; i++ {
		reconcileItem(t, wi, "item-r")
	}
	reconcileItem(t, wi, "item-r") // creates the build run
	var old factoryv1.AgentRun
	for _, r := range listAgentRuns(t, c) {
		if r.Spec.Stage == "build" {
			old = r
		}
	}
	if old.Name == "" {
		t.Fatalf("no build run")
	}
	inflight := &controller.AgentRunReconciler{Client: c, Scheme: scheme, Provider: runtimepkg.NewFake()} // never finishes
	if _, err := inflight.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: old.Name, Namespace: "default"}}); err != nil {
		t.Fatal(err)
	}
	if p := getRun(t, c, old.Name).Status.Phase; p != factoryv1.RunRunning {
		t.Fatalf("old run phase = %q, want Running", p)
	}

	requestRestart(t, c, "item-r", "r1", "build")
	reconcileItem(t, wi, "item-r")
	if _, err := inflight.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: old.Name, Namespace: "default"}}); err != nil {
		t.Fatal(err)
	}
	stopped := getRun(t, c, old.Name)
	if stopped.Status.Phase != factoryv1.RunFailed || stopped.Status.Conditions[0].Reason != "Superseded" {
		t.Fatalf("superseded run = %s %+v, want Failed/Superseded", stopped.Status.Phase, stopped.Status.Conditions)
	}
	// An artifact the superseded run still delivers is history, never live input.
	name, err := artifact.Record(context.Background(), c, getItem(t, c, "item-r"), stopped, "plan", "late")
	if err != nil {
		t.Fatal(err)
	}
	var a factoryv1.Artifact
	if err := c.Get(context.Background(), types.NamespacedName{Name: name, Namespace: "default"}, &a); err != nil {
		t.Fatal(err)
	}
	if a.Labels[factoryv1.RestartSupersededLabel] != "r1" {
		t.Fatalf("late artifact labels = %v, want superseded by r1", a.Labels)
	}
	// The engine does not fail on the superseded run's failure: it runs a fresh build and reaches the review gate.
	got := drive(t, wi, ar, c, "item-r", func(i *factoryv1.WorkItem) bool {
		return i.Status.Stage == "review" && i.Status.Phase == "AwaitingApproval"
	})
	if got.Status.Phase == "Failed" {
		t.Fatalf("the superseded run failed the item: %s", got.Status.Message)
	}
}

// AC-M24-18: a workflow that cannot be loaded does not consume the restart: the reconcile errors and retries, and the
// restart is handled once the workflow is back.
func TestAC_M24_18_TransientErrorDoesNotConsumeRestart(t *testing.T) {
	scheme := testScheme(t)
	wf := restartWorkflow()
	c := testClient(t, scheme, wf, itemOf("item-r", "restartable"))
	wi, ar := reconcilers(scheme, c, doneFake())
	drive(t, wi, ar, c, "item-r", reached("AwaitingApproval"))

	if err := c.Delete(context.Background(), wf); err != nil {
		t.Fatal(err)
	}
	requestRestart(t, c, "item-r", "r1", "plan")
	if _, err := wi.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "item-r", Namespace: "default"}}); err == nil {
		t.Fatalf("a missing workflow did not error (no retry)")
	}
	if h := getItem(t, c, "item-r").Status.RestartHandled; h != "" {
		t.Fatalf("restart consumed by a transient error: handled=%q", h)
	}
	wf = restartWorkflow()
	if err := c.Create(context.Background(), wf); err != nil {
		t.Fatal(err)
	}
	reconcileItem(t, wi, "item-r")
	if got := getItem(t, c, "item-r"); got.Status.RestartHandled != "r1" || got.Status.Stage != "plan" {
		t.Fatalf("after recovery: %+v", got.Status)
	}
}

// AC-M24-19: deleting an AgentRun reclaims its session directory, and a re-created AgentRun of the same name (a
// re-created item) executes fresh — it never inherits a stale result left on disk by a previous run of that name.
func TestAC_M24_19_RecreatedRunExecutesFresh(t *testing.T) {
	requireBwrap(t)
	nodePath, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not available")
	}
	nodePath, _ = filepath.Abs(nodePath)
	binDir, _ := filepath.Abs(filepath.Join("..", "..", "bin"))
	_ = os.MkdirAll(binDir, 0o755)
	socketPath := filepath.Join(binDir, "control-m24.sock")
	_ = os.Remove(socketPath)
	issuer := servicesOnSocket(t, socketPath)
	runner, _ := filepath.Abs(filepath.Join("..", "..", "..", "dataplane", "src", "runner", "run.mjs"))
	root, mirror := t.TempDir(), t.TempDir()
	binds := []string{filepath.Dir(nodePath), filepath.Dir(filepath.Dir(nodePath))}

	scheme := testScheme(t)
	run := agentRun("run-1")
	run.UID = "uid-1"
	run.Spec.Outputs = []string{"implementation-plan"}
	c := testClient(t, scheme, artifactTypeResource(t, "implementation-plan"), planItem("item-1"), run)
	rec := &controller.AgentRunReconciler{
		Client: c, Scheme: scheme,
		Provider: backend.NewBwrapProvider(root, runner, nodePath, socketPath, binds),
		Ingestor: &ingest.GitBundleIngest{Root: mirror}, Recorder: transcript.NewMemory(), Tokens: issuer,
		ArtifactTypes: artifactResolver(c),
	}
	key := types.NamespacedName{Name: "run-1", Namespace: "default"}
	finish := func() *factoryv1.AgentRun {
		t.Helper()
		deadline := time.Now().Add(90 * time.Second)
		for time.Now().Before(deadline) {
			if _, err := rec.Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
				t.Fatalf("reconcile: %v", err)
			}
			if got := getRun(t, c, "run-1"); got.Status.Phase == factoryv1.RunSucceeded || got.Status.Phase == factoryv1.RunFailed {
				return got
			}
			time.Sleep(200 * time.Millisecond)
		}
		t.Fatalf("run-1 did not finish")
		return nil
	}
	if got := finish(); got.Status.Phase != factoryv1.RunSucceeded {
		t.Fatalf("first run = %s %s", got.Status.Phase, got.Status.Message)
	}
	runDir := filepath.Join(root, "default", "item-1", "run-1")

	// Deleting the AgentRun reclaims its session directory (finalizer).
	if err := c.Delete(context.Background(), getRun(t, c, "run-1")); err != nil {
		t.Fatal(err)
	}
	if _, err := rec.Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(runDir); !os.IsNotExist(err) {
		t.Fatalf("the deleted run's session dir survived: %v", err)
	}

	// A stale directory of the same name (left by an older AgentRun, e.g. before the finalizer existed) is not
	// inherited by the re-created run: it carries a failed result the new run must not report.
	if err := os.MkdirAll(runDir, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(runDir, "result.json"), []byte(`{"status":"failed","message":"stale result"}`), 0o644)
	_ = os.WriteFile(runDir+".uid", []byte("uid-old"), 0o644)

	again := agentRun("run-1")
	again.UID = "uid-2"
	again.Spec.Outputs = []string{"implementation-plan"}
	again.CreationTimestamp = metav1.Now()
	if err := c.Create(context.Background(), again); err != nil {
		t.Fatal(err)
	}
	got := finish()
	if got.Status.Phase != factoryv1.RunSucceeded {
		t.Fatalf("re-created run = %s %q, want a fresh success (not the stale result)", got.Status.Phase, got.Status.Message)
	}
	if uid, _ := os.ReadFile(runDir + ".uid"); string(uid) != "uid-2" {
		t.Fatalf("run dir owner = %q, want uid-2", uid)
	}
}
