// Acceptance test for durable backend state: a restart reattaches to a run on disk and never re-executes it.
// Registry: acceptance/criteria.yaml (ADR-0100).
package acceptance

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/backend"
	"github.com/ron96g/beltwise/controlplane/internal/controller"
	"github.com/ron96g/beltwise/controlplane/internal/ingest"
	"github.com/ron96g/beltwise/controlplane/internal/transcript"
)

// AC-M1-8: after a run has produced a result on the bwrap backend, a control-plane restart reattaches to it — it
// observes the result from disk and does not re-execute the run.
func TestAC_M1_8_BackendReattachesWithoutReExecuting(t *testing.T) {
	requireBwrap(t)
	nodePath, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not available; skipping the durable-backend acceptance test")
	}
	nodePath, err = filepath.Abs(nodePath)
	if err != nil {
		t.Fatal(err)
	}

	binDir, err := filepath.Abs(filepath.Join("..", "..", "bin"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	socketPath := filepath.Join(binDir, "control.sock")
	_ = os.Remove(socketPath)
	issuer := servicesOnSocket(t, socketPath)

	runner, err := filepath.Abs(filepath.Join("..", "..", "..", "dataplane", "src", "runner", "run.mjs"))
	if err != nil {
		t.Fatal(err)
	}
	// Hermetic: a fresh sessions root (shared by both providers, so the restart reattaches to the same disk state) and
	// a fresh mirror, so a repeat run cannot reattach to a stale result.json.
	root := t.TempDir()
	mirror := t.TempDir()
	binds := []string{filepath.Dir(nodePath), filepath.Dir(filepath.Dir(nodePath))}

	run := agentRun("run-1")
	// The run declares the artifact it reports, so the controller records it (an undeclared artifact is refused, AC-M19-4).
	run.Spec.Outputs = []string{"implementation-plan"}
	scheme := testScheme(t)
	// The run is owned by an item, so the runner's reported artifact is validated and recorded (AC-M14-2).
	c := testClient(t, scheme, artifactTypeResource(t, "implementation-plan"), planItem("item-1"), run)
	key := types.NamespacedName{Name: "run-1", Namespace: "default"}

	// Start the run; it reaches Running and executes in the background.
	first := &controller.AgentRunReconciler{
		Client: c, Scheme: scheme,
		Provider: backend.NewBwrapProvider(root, runner, nodePath, socketPath, binds),
		Ingestor: &ingest.GitBundleIngest{Root: mirror}, Recorder: transcript.NewMemory(), Tokens: issuer,
		ArtifactTypes: artifactResolver(c),
	}
	if _, err := first.Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatalf("reconcile: %v", err)
	}

	// Wait for the runner to write its result on disk, without letting the reconciler write status (a crash right
	// after the run finished, before the status was recorded).
	resultPath := filepath.Join(root, "default", "item-1", "run-1", "result.json")
	deadline := time.Now().Add(90 * time.Second)
	for {
		if _, err := os.Stat(resultPath); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the run produced no result under %s", filepath.Dir(resultPath))
		}
		time.Sleep(100 * time.Millisecond)
	}
	before, err := os.Stat(resultPath)
	if err != nil {
		t.Fatal(err)
	}

	// A restart: a new provider and reconciler over the same root. It must observe the result, not re-execute.
	restarted := &controller.AgentRunReconciler{
		Client: c, Scheme: scheme,
		Provider: backend.NewBwrapProvider(root, runner, nodePath, socketPath, binds),
		Ingestor: &ingest.GitBundleIngest{Root: mirror}, Recorder: transcript.NewMemory(), Tokens: issuer,
		ArtifactTypes: artifactResolver(c),
	}
	for i := 0; i < 5; i++ {
		if _, err := restarted.Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
			t.Fatalf("reconcile: %v", err)
		}
		phase := getRun(t, c, "run-1").Status.Phase
		if phase == factoryv1.RunSucceeded || phase == factoryv1.RunFailed {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}

	got := getRun(t, c, "run-1")
	if got.Status.Phase != factoryv1.RunSucceeded {
		t.Fatalf("phase = %q (%s), want %q", got.Status.Phase, got.Status.Message, factoryv1.RunSucceeded)
	}
	after, err := os.Stat(resultPath)
	if err != nil {
		t.Fatal(err)
	}
	if !after.ModTime().Equal(before.ModTime()) {
		t.Fatal("the run was re-executed after the restart (result.json was rewritten)")
	}
	if got.Status.ExportRef == "" {
		t.Fatal("exportRef is empty")
	}

	// The restarted reconciler still validated and recorded the runner's typed artifact (AC-M14-2, ADR-0113 §2).
	arts := listArtifacts(t, c)
	if len(arts) != 1 {
		t.Fatalf("artifacts = %d, want 1 (the runner's implementation-plan)", len(arts))
	}
	if arts[0].Spec.ArtifactTypeRef.Name != "implementation-plan" {
		t.Fatalf("artifact type = %q, want implementation-plan", arts[0].Spec.ArtifactTypeRef.Name)
	}
}
