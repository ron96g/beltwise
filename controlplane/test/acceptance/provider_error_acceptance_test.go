// Acceptance test for a provider error failing the run loudly (C5, ADR-0125): the data plane reports the run failed
// with the provider's message, and the control plane records it on the AgentRun's status and condition, so the failure
// is visible on the item rather than a silent loop.
// Registry: acceptance/criteria.yaml (ADR-0100).
package acceptance

import (
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/controller"
	runtimepkg "github.com/ron96g/beltwise/controlplane/internal/runtime"
)

// AC-C5-4: a run that fails on a provider error is recorded as Failed with the provider's message — never a silent
// step-budget loop. The data plane ends the run with the provider's error (ADR-0125); the control plane records it in
// `status.message` and the Ready condition.
func TestAC_C5_4_ProviderErrorFailsTheRunLoudly(t *testing.T) {
	scheme := testScheme(t)
	run := agentRun("run-1")
	dp := runtimepkg.NewFake()
	dp.Done = true
	dp.Result = runtimepkg.RunResult{
		Status:  runtimepkg.RunFailed,
		Message: "model provider https://openrouter.ai/api/v1 returned 402: insufficient credits",
	}
	c := testClient(t, scheme, planItem("item-1"), run)
	r := &controller.AgentRunReconciler{Client: c, Scheme: scheme, Provider: dp}

	reconcile(t, r, "run-1")
	reconcile(t, r, "run-1")

	got := getRun(t, c, "run-1")
	if got.Status.Phase != factoryv1.RunFailed {
		t.Fatalf("phase = %q, want Failed", got.Status.Phase)
	}
	if !strings.Contains(got.Status.Message, "402") || !strings.Contains(got.Status.Message, "insufficient credits") {
		t.Fatalf("failure message = %q, want the provider's error", got.Status.Message)
	}
	cond := meta.FindStatusCondition(got.Status.Conditions, "Ready")
	if cond == nil || cond.Status != metav1.ConditionFalse || !strings.Contains(cond.Message, "insufficient credits") {
		t.Fatalf("Ready condition = %+v, want False naming the provider error", cond)
	}
}
