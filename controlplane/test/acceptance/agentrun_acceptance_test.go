// Package acceptance holds the control plane's acceptance tests (proof-based verification, ADR-0100).
//
// Each test names the acceptance criterion it proves (AC-<item>-<n>); the registry is acceptance/criteria.yaml.
// Acceptance tests exercise the public surface — a CRD's controller behaviour, the API, the boundary — not the
// implementation. Unit tests live beside the code; these prove the feature works as designed.
package acceptance

import (
	"context"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/controller"
	runtimepkg "github.com/ron96g/beltwise/controlplane/internal/runtime"
)

// AC-M1-1: applying an AgentRun creates the item's session and starts the run; the AgentRun reaches phase Running.
func TestAC_M1_1_AgentRunStartsOnSession(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := factoryv1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}

	run := &factoryv1.AgentRun{
		ObjectMeta: metav1.ObjectMeta{Name: "run-1", Namespace: "default"},
		Spec: factoryv1.AgentRunSpec{
			WorkItemRef: factoryv1.LocalRef{Name: "item-1"},
			AgentRef:    factoryv1.LocalRef{Name: "developer"},
			Stage:       "implement",
			Step:        "edit",
			MaxSteps:    40,
			TTLSeconds:  900,
		},
	}

	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(run).WithStatusSubresource(run).Build()
	dataPlane := runtimepkg.NewFake()
	r := &controller.AgentRunReconciler{Client: c, Scheme: scheme, Provider: dataPlane}

	key := types.NamespacedName{Name: "run-1", Namespace: "default"}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatalf("reconcile: %v", err)
	}

	var got factoryv1.AgentRun
	if err := c.Get(context.Background(), key, &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.Phase != factoryv1.RunRunning {
		t.Fatalf("phase = %q, want %q", got.Status.Phase, factoryv1.RunRunning)
	}
	if runs := dataPlane.StartedRuns("default", "item-1"); len(runs) != 1 || runs[0] != "run-1" {
		t.Fatalf("started runs = %v, want [run-1]", runs)
	}
}
