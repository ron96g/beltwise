// Acceptance test for the real data-plane runner on the bwrap backend.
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

// AC-M1-7: a data-plane runner executes an AgentRun end to end inside bwrap — calling the model proxy and a tool,
// writing a commit and exporting it — and the AgentRun completes on the real backend.
func TestAC_M1_7_RealRunnerCompletesARun(t *testing.T) {
	requireBwrap(t)
	nodePath, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not available; skipping the runner acceptance test")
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

	// A per-test sessions root: a persistent one lets the provider reattach to a previous run's result.json, so the
	// test would pass without executing. t.TempDir() makes the run genuinely execute every time.
	provider := backend.NewBwrapProvider(
		t.TempDir(),
		runner, nodePath, socketPath,
		[]string{
			filepath.Dir(nodePath),               // node's bin directory
			filepath.Dir(filepath.Dir(nodePath)), // the toolchain prefix (shared libraries)
		},
	)

	mirror := t.TempDir()
	run := agentRun("run-1")
	// The run declares the artifact it reports, so the controller records it (an undeclared artifact is refused, AC-M19-4).
	run.Spec.Outputs = []string{"implementation-plan"}
	scheme := testScheme(t)
	// The run is owned by an item, and the reconciler has the artifact resolver, so the runner's reported artifact is
	// validated and recorded (AC-M14-2) — not silently dropped.
	c := testClient(t, scheme, artifactTypeResource(t, "implementation-plan"), planItem("item-1"), run)
	r := &controller.AgentRunReconciler{
		Client: c, Scheme: scheme,
		Provider:      provider,
		Ingestor:      &ingest.GitBundleIngest{Root: mirror},
		Recorder:      transcript.NewMemory(),
		Tokens:        issuer,
		ArtifactTypes: artifactResolver(c),
	}

	key := types.NamespacedName{Name: "run-1", Namespace: "default"}
	deadline := time.Now().Add(90 * time.Second)
	for {
		if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
			t.Fatalf("reconcile: %v", err)
		}
		got := getRun(t, c, "run-1")
		if got.Status.Phase == factoryv1.RunSucceeded || got.Status.Phase == factoryv1.RunFailed {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out; phase = %q, message = %q", got.Status.Phase, got.Status.Message)
		}
		time.Sleep(200 * time.Millisecond)
	}

	got := getRun(t, c, "run-1")
	if got.Status.Phase != factoryv1.RunSucceeded {
		t.Fatalf("phase = %q (%s), want %q", got.Status.Phase, got.Status.Message, factoryv1.RunSucceeded)
	}
	if got.Status.ExportRef == "" {
		t.Fatal("exportRef is empty")
	}
	have := trim(gitRun(t, filepath.Join(mirror, "run-1"), "rev-parse", "FETCH_HEAD"))
	if have != got.Status.ExportRef {
		t.Fatalf("mirror commit = %q, status exportRef = %q", have, got.Status.ExportRef)
	}

	// The real runner reported a typed artifact; the controller validated it against its ArtifactType and recorded it,
	// owned by the item (AC-M14-2, ADR-0113 §2).
	arts := listArtifacts(t, c)
	if len(arts) != 1 {
		t.Fatalf("artifacts = %d, want 1 (the runner's implementation-plan)", len(arts))
	}
	if arts[0].Spec.ArtifactTypeRef.Name != "implementation-plan" {
		t.Fatalf("artifact type = %q, want implementation-plan", arts[0].Spec.ArtifactTypeRef.Name)
	}
	if len(arts[0].OwnerReferences) != 1 || arts[0].OwnerReferences[0].Kind != "WorkItem" || arts[0].OwnerReferences[0].Name != "item-1" {
		t.Fatalf("artifact owners = %+v, want the item", arts[0].OwnerReferences)
	}
}
