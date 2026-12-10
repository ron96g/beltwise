// Acceptance tests for the artifact refusal contract (M19, ADR-0113 §3): an artifact a run reports whose type is not
// one of the run's declared outputs is refused — a note is recorded on the run, nothing is created — and the run still
// succeeds, mirroring the `publish_artifact` tool; a declared output that is non-conforming still fails the run.
// Registry: acceptance/criteria.yaml (ADR-0100).
package acceptance

import (
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/controller"
	runtimepkg "github.com/ron96g/beltwise/controlplane/internal/runtime"
)

// reportingRun is a run that declares `outputs` and, in its finish payload, reports the drafts the fake data plane
// returns. It is driven directly, so the test exercises exactly the result-fallback path the live failure hit.
func reportingRun(outputs []string, drafts []runtimepkg.Artifact) (*factoryv1.AgentRun, *runtimepkg.Fake) {
	run := &factoryv1.AgentRun{
		ObjectMeta: metav1.ObjectMeta{Name: "run-1", Namespace: "default"},
		Spec: factoryv1.AgentRunSpec{
			WorkItemRef: factoryv1.LocalRef{Name: "item-1"},
			AgentRef:    factoryv1.LocalRef{Name: "triager"},
			Stage:       "classify", Step: "auto-classify",
			Outputs:  outputs,
			MaxSteps: 40, TTLSeconds: 900,
		},
	}
	dp := runtimepkg.NewFake()
	dp.Done = true
	dp.Result = runtimepkg.RunResult{Status: runtimepkg.RunSucceeded, Artifacts: drafts}
	return run, dp
}

// AC-M19-4: an artifact a run reports whose type is not one of the run's declared outputs is refused, not fatal — a
// note is recorded on the run, nothing is created, and the run still succeeds (ADR-0113 §3). This is the exact shape
// of the live failure: the classify step declared no outputs but the triager reported a `classification` artifact.
func TestAC_M19_4_UndeclaredReportedArtifactIsRefusedNotFatal(t *testing.T) {
	scheme := testScheme(t)
	// The run declares `research-notes` but reports `classification` — a type it may not publish (and that is not even
	// defined): the type is refused before any resolution, so a stray artifact never kills the run.
	run, dp := reportingRun([]string{"research-notes"}, []runtimepkg.Artifact{
		{Type: "classification", Format: "json", Content: `{"type":"feature","priority":"P3"}`},
	})
	objs := []client.Object{artifactTypeResource(t, "research-notes"), planItem("item-1"), run}
	c := testClient(t, scheme, objs...)
	r := &controller.AgentRunReconciler{Client: c, Scheme: scheme, Provider: dp, ArtifactTypes: artifactResolver(c)}

	reconcile(t, r, "run-1")
	reconcile(t, r, "run-1")

	got := getRun(t, c, "run-1")
	if got.Status.Phase != factoryv1.RunSucceeded {
		t.Fatalf("phase = %q, want Succeeded (an undeclared artifact must not fail the run): message=%q", got.Status.Phase, got.Status.Message)
	}
	// Nothing was created: the refused artifact is never recorded.
	if arts := listArtifacts(t, c); len(arts) != 0 {
		t.Fatalf("artifacts = %d, want 0 (the undeclared artifact is refused, nothing created)", len(arts))
	}
	// The refusal is a note on the run (a condition), never only a log line.
	cond := meta.FindStatusCondition(got.Status.Conditions, "Artifacts")
	if cond == nil {
		t.Fatalf("the run does not record the refused artifact: %+v", got.Status.Conditions)
	}
	if cond.Status != metav1.ConditionFalse || !strings.Contains(cond.Message, "classification") {
		t.Fatalf("refusal condition = %+v, want False naming classification", cond)
	}
}

// AC-M19-4: a declared output that is non-conforming (a schema violation) still fails the run and records nothing — a
// model cannot advance on malformed output (ADR-0113 §3).
func TestAC_M19_4_DeclaredNonConformingArtifactFailsTheRun(t *testing.T) {
	scheme := testScheme(t)
	// The run declares `implementation-plan` (which it may publish) but reports content that violates the type's JSON
	// Schema (the required `decisions` array is missing).
	run, dp := reportingRun([]string{"implementation-plan"}, []runtimepkg.Artifact{
		{Type: "implementation-plan", Format: "json", Content: `{"risks":"Low"}`},
	})
	objs := []client.Object{artifactTypeResource(t, "implementation-plan"), planItem("item-1"), run}
	c := testClient(t, scheme, objs...)
	r := &controller.AgentRunReconciler{Client: c, Scheme: scheme, Provider: dp, ArtifactTypes: artifactResolver(c)}

	reconcile(t, r, "run-1")
	reconcile(t, r, "run-1")

	got := getRun(t, c, "run-1")
	if got.Status.Phase != factoryv1.RunFailed {
		t.Fatalf("phase = %q, want Failed (a non-conforming declared output fails the run)", got.Status.Phase)
	}
	if !strings.Contains(got.Status.Message, "implementation-plan") {
		t.Fatalf("failure message = %q, want it to name the declared output", got.Status.Message)
	}
	if arts := listArtifacts(t, c); len(arts) != 0 {
		t.Fatalf("artifacts = %d, want 0 (a rejected artifact records nothing)", len(arts))
	}
}
