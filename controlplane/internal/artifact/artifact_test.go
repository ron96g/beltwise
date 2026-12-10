package artifact

import (
	"context"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
)

func artifactScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := factoryv1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	return scheme
}

// AC-M15-2: supersession is scoped per Unit. With two Units' unit-result artifacts in the same stage, recording Unit
// B's result does not mark Unit A's result superseded; a newer result of the same Unit does supersede that Unit's
// older one, and a stage-level artifact (unit "") still supersedes as before (ADR-0114 §2).
func TestAC_M15_2_UnitResultSupersessionIsScopedPerUnit(t *testing.T) {
	c := fake.NewClientBuilder().WithScheme(artifactScheme(t)).Build()
	ctx := context.Background()

	item := &factoryv1.WorkItem{ObjectMeta: metav1.ObjectMeta{Name: "item-1", Namespace: "default", UID: "item-uid"}}
	const stage = "implement"

	record := func(runName, unit, typ, content string) string {
		t.Helper()
		run := &factoryv1.AgentRun{
			ObjectMeta: metav1.ObjectMeta{Name: runName, Namespace: "default"},
			Spec: factoryv1.AgentRunSpec{
				WorkItemRef: factoryv1.LocalRef{Name: item.Name, Namespace: item.Namespace},
				Stage:       stage,
				Unit:        unit,
			},
		}
		name, err := Record(ctx, c, item, run, typ, content)
		if err != nil {
			t.Fatalf("Record(%s): %v", runName, err)
		}
		return name
	}
	get := func(name string) factoryv1.Artifact {
		t.Helper()
		var a factoryv1.Artifact
		if err := c.Get(ctx, types.NamespacedName{Namespace: "default", Name: name}, &a); err != nil {
			t.Fatalf("get %s: %v", name, err)
		}
		return a
	}
	superseded := func(name string) bool {
		return get(name).Labels[factoryv1.ArtifactSupersededLabel] == "true"
	}

	// A stage-level artifact (unit "") behaves exactly as before: a newer one of the same (stage, type) supersedes it.
	planV1 := record("plan-1", "", "implementation-plan", "plan v1")
	planV2 := record("plan-2", "", "implementation-plan", "plan v2")
	if !superseded(planV1) {
		t.Errorf("a newer stage-level artifact should supersede the older one (%s not superseded)", planV1)
	}
	if superseded(planV2) {
		t.Errorf("the newest stage-level artifact must not be superseded (%s)", planV2)
	}
	if got := get(planV1).Labels[factoryv1.ArtifactUnitLabel]; got != "" {
		t.Errorf("a stage-level artifact must carry no unit label, got %q", got)
	}

	// Two Units' results in the same stage, same type.
	unitA := record("run-a", "A", "unit-result", `{"unit":"A","outcome":"complete"}`)
	unitB := record("run-b", "B", "unit-result", `{"unit":"B","outcome":"complete"}`)
	if got := get(unitA).Labels[factoryv1.ArtifactUnitLabel]; got != "A" {
		t.Errorf("unit A's result must carry the unit label, got %q", got)
	}
	// Recording Unit B's result must not supersede Unit A's result.
	if superseded(unitA) {
		t.Errorf("unit B's result must not supersede unit A's result (%s)", unitA)
	}
	if superseded(unitB) {
		t.Errorf("the newest result of unit B must not be superseded (%s)", unitB)
	}

	// A newer result of the same Unit supersedes that Unit's older result — and only that Unit's.
	unitA2 := record("run-a2", "A", "unit-result", `{"unit":"A","outcome":"complete"}`)
	if !superseded(unitA) {
		t.Errorf("a newer result of unit A should supersede unit A's older result (%s)", unitA)
	}
	if superseded(unitA2) {
		t.Errorf("the newest result of unit A must not be superseded (%s)", unitA2)
	}
	if superseded(unitB) {
		t.Errorf("unit A's newer result must not supersede unit B's result (%s)", unitB)
	}
}
