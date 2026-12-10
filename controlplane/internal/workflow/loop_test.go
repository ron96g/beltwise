package workflow

import (
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
)

// AC-C18-2: the compiler accepts a loop without goto (redo the block) on a check signal, and rejects an unknown signal
// or a goto to an unknown stage.
func TestLoopCompiles(t *testing.T) {
	wf := func(lp *factoryv1.StageLoopSpec) *factoryv1.Workflow {
		return &factoryv1.Workflow{ObjectMeta: metav1.ObjectMeta{Name: "w"}, Spec: factoryv1.WorkflowSpec{Phases: []factoryv1.WorkflowPhase{{Name: "p",
			Stages: []factoryv1.StageSpec{{Name: "implement", AgentRef: &factoryv1.LocalRef{Name: "dev"}, Loop: lp}}}}}}
	}
	if _, err := Compile(wf(&factoryv1.StageLoopSpec{When: &factoryv1.LoopWhenSpec{Check: "failed"}, MaxAttempts: 3})); err != nil {
		t.Fatalf("goto-less check loop: %v", err)
	}
	if _, err := Compile(wf(&factoryv1.StageLoopSpec{When: &factoryv1.LoopWhenSpec{}, MaxAttempts: 1})); err == nil || !strings.Contains(err.Error(), "signal") {
		t.Fatalf("no signal: %v", err)
	}
	if _, err := Compile(wf(&factoryv1.StageLoopSpec{When: &factoryv1.LoopWhenSpec{Outcome: "x"}, Goto: "nope", MaxAttempts: 1})); err == nil {
		t.Fatal("unknown goto accepted")
	}
}
