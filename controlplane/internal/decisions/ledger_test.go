package decisions

import (
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
)

func sheet(name string, at time.Time, answers ...factoryv1.DecisionAnswer) factoryv1.Clarification {
	return factoryv1.Clarification{ObjectMeta: metav1.ObjectMeta{Name: name, CreationTimestamp: metav1.NewTime(at)},
		Spec: factoryv1.ClarificationSpec{WorkItemRef: factoryv1.LocalRef{Name: "it"}, Decisions: []factoryv1.DecisionQuestion{{ID: "D1", Question: "Q1?"}, {ID: "D4", Question: "Q4?"}},
			DecisionAnswers: answers, AnsweredBy: "console"}}
}

// AC-C12-4: the ledger is built from the item's live answered sheets, newest answer per id winning; superseded and
// unanswered sheets and other items are ignored; it renders as the planner's input.
func TestLedger(t *testing.T) {
	t0 := time.Now()
	superseded := sheet("old", t0, factoryv1.DecisionAnswer{DecisionID: "D1", Choice: "x"})
	superseded.Labels = map[string]string{factoryv1.RestartSupersededLabel: "r"}
	other := sheet("other", t0)
	other.Spec.WorkItemRef.Name = "else"
	other.Spec.DecisionAnswers = []factoryv1.DecisionAnswer{{DecisionID: "D9", Choice: "a"}}
	l := Build("it", []factoryv1.Clarification{
		sheet("r2", t0.Add(2*time.Minute), factoryv1.DecisionAnswer{DecisionID: "D1", Choice: "b"}),
		sheet("r1", t0.Add(time.Minute), factoryv1.DecisionAnswer{DecisionID: "D1", Choice: "a"}, factoryv1.DecisionAnswer{DecisionID: "D4", Choice: "other", Note: "job"}),
		superseded, other, sheet("open", t0.Add(3*time.Minute)),
	})
	if len(l) != 2 || l["D1"].Choice != "b" || l["D1"].Clarification != "r2" || l["D4"].Answer() != "other: job" || l["D1"].Question != "Q1?" {
		t.Fatalf("ledger = %+v", l)
	}
	if r := l.Render(); !strings.Contains(r, "## D4") || !strings.Contains(r, "- note: job") || !strings.Contains(r, "`resolved`") {
		t.Fatalf("render = %s", r)
	}
	if v := Validate(`{"risks":"x","decisions":[],"resolved":[{"id":"D1","question":"Q1?","choice":"b","appliedIn":"x"},{"id":"D4","question":"Q4?","choice":"other","note":"job","appliedIn":"y"}]}`, l); len(v) != 0 {
		t.Fatalf("valid plan: %v", v)
	}
}
