// Acceptance test for the run's reported outcome: the outcome the data plane records in result.json reaches
// AgentRun.status.result.outcome, which a decision/step gate routes on (M17, ADR-0117 §3/§4).
// Registry: acceptance/criteria.yaml (ADR-0100).
package acceptance

import (
	"os"
	"path/filepath"
	"testing"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/backend"
	"github.com/ron96g/beltwise/controlplane/internal/controller"
)

// AC-M17-4: the outcome the run reported in its accepted finish payload flows through the run's result into
// AgentRun.status.result.outcome. The proof goes through the public surface — the boundary's result.json (as the data
// plane writes it) and the AgentRun controller — so the whole chain from the model's finish to status.outcome is
// exercised. A run that reported no outcome leaves status.outcome empty (never invented), so a step that declares
// outcomes but reports none stays a visible failure (AC-M17-2).
func TestAC_M17_4_ReportedOutcomeReachesStatusOutcome(t *testing.T) {
	root := t.TempDir()
	// The run directory the backend reattaches to (a completed run on disk), with the result the data plane wrote:
	// status succeeded and the structured outcome `accept` from the accepted finish payload.
	runDir := filepath.Join(root, "default", "item-1", "run-1")
	if err := os.MkdirAll(runDir, 0o755); err != nil {
		t.Fatal(err)
	}
	result := `{"status":"succeeded","message":"run completed","outcome":"accept","finish":{"summary":"triaged"}}`
	if err := os.WriteFile(filepath.Join(runDir, "result.json"), []byte(result), 0o644); err != nil {
		t.Fatal(err)
	}

	// A real bwrap backend over the sessions root: because the run directory exists it reattaches (no sandbox executes),
	// so the test reads the boundary's result.json exactly as a restarting control plane would.
	provider := backend.NewBwrapProvider(root, "", "", "", nil)
	scheme := testScheme(t)
	c := testClient(t, scheme, planItem("item-1"), agentRun("run-1"))
	r := &controller.AgentRunReconciler{Client: c, Scheme: scheme, Provider: provider}

	// The first reconcile starts (reattaches to) the run; the second polls it and records the result.
	reconcile(t, r, "run-1")
	reconcile(t, r, "run-1")

	got := getRun(t, c, "run-1")
	if got.Status.Phase != factoryv1.RunSucceeded {
		t.Fatalf("phase = %q (%s), want %q", got.Status.Phase, got.Status.Message, factoryv1.RunSucceeded)
	}
	if got.Status.Result == nil || got.Status.Result.Outcome != "accept" {
		t.Fatalf("status.result = %+v, want the reported outcome accept", got.Status.Result)
	}

	// A run that reported no outcome records none: the missing verdict is never defaulted.
	root2 := t.TempDir()
	runDir2 := filepath.Join(root2, "default", "item-1", "run-1")
	if err := os.MkdirAll(runDir2, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(runDir2, "result.json"), []byte(`{"status":"succeeded"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	provider2 := backend.NewBwrapProvider(root2, "", "", "", nil)
	c2 := testClient(t, scheme, planItem("item-1"), agentRun("run-1"))
	r2 := &controller.AgentRunReconciler{Client: c2, Scheme: scheme, Provider: provider2}
	reconcile(t, r2, "run-1")
	reconcile(t, r2, "run-1")

	got2 := getRun(t, c2, "run-1")
	if got2.Status.Result == nil || got2.Status.Result.Outcome != "" {
		t.Fatalf("status.result = %+v, want an empty outcome when the run reported none", got2.Status.Result)
	}
}
