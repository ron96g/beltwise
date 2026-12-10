// Acceptance tests for the Kanban board (M43, ADR-0194): the item summary's derived workflow phase.
// Registry: acceptance/criteria.yaml (ADR-0100).
package acceptance

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/ron96g/beltwise/controlplane/internal/transcript"
	"github.com/ron96g/beltwise/controlplane/internal/ui"
)

// AC-M43-7: the item summary carries the phase of the item's current stage in its workflow, omitted when unknown.
func TestAC_M43_7_ItemSummaryWorkflowPhase(t *testing.T) {
	wf := &factoryv1.Workflow{
		ObjectMeta: metav1.ObjectMeta{Name: "factory-plan", Namespace: "default"},
		Spec: factoryv1.WorkflowSpec{Phases: []factoryv1.WorkflowPhase{
			{Name: "inception", Stages: []factoryv1.StageSpec{{Name: "plan"}}},
			{Name: "construction", Stages: []factoryv1.StageSpec{{Name: "implement"}}},
		}},
	}
	withStage := func(name, workflow, stage string, minutes int) *factoryv1.WorkItem {
		it := workItem(name, at(minutes))
		if workflow != "" {
			it.Spec.WorkflowRef = &factoryv1.LocalRef{Name: workflow}
		}
		it.Status.Stage = stage
		return it
	}
	items := []*factoryv1.WorkItem{
		withStage("planning", "factory-plan", "plan", 0),
		withStage("building", "factory-plan", "implement", 1),
		withStage("unknown-stage", "factory-plan", "gone", 2),
		withStage("unknown-workflow", "missing", "plan", 3),
		withStage("no-workflow", "", "plan", 4),
	}
	c := testClient(t, testScheme(t), wf)
	for _, it := range items {
		st := it.Status
		if err := c.Create(t.Context(), it); err != nil {
			t.Fatal(err)
		}
		it.Status = st
		if err := c.Status().Update(t.Context(), it); err != nil {
			t.Fatal(err)
		}
	}
	h := &ui.Handler{Client: c, Recorder: transcript.NewMemory(), Namespace: "default"}
	code, body := uiGet(t, uiServer(t, h), "/api/v1/workitems")
	if code != http.StatusOK {
		t.Fatalf("GET /api/v1/workitems = %d", code)
	}
	var raw []map[string]any
	if err := json.Unmarshal(body, &raw); err != nil {
		t.Fatal(err)
	}
	if got := phasesOf(t, raw); len(got) != 2 || got["planning"] != "inception" || got["building"] != "construction" {
		t.Fatalf("workflowPhase = %v, want planning=inception, building=construction (absent for unknown stage/workflow)", got)
	}

	// A failed Workflow read never fails the list: the items are served without workflowPhase.
	h = &ui.Handler{Client: failingWorkflows{c}, Recorder: transcript.NewMemory(), Namespace: "default"}
	code, body = uiGet(t, uiServer(t, h), "/api/v1/workitems")
	if code != http.StatusOK {
		t.Fatalf("GET /api/v1/workitems with a failing Workflow list = %d, want 200", code)
	}
	raw = nil
	if err := json.Unmarshal(body, &raw); err != nil {
		t.Fatal(err)
	}
	if len(raw) != len(items) {
		t.Fatalf("items = %d, want %d", len(raw), len(items))
	}
	if got := phasesOf(t, raw); len(got) != 0 {
		t.Fatalf("workflowPhase = %v, want none when the Workflows cannot be read", got)
	}
}

// failingWorkflows fails every Workflow list, as an API server error would.
type failingWorkflows struct{ client.Client }

func (f failingWorkflows) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	if _, ok := list.(*factoryv1.WorkflowList); ok {
		return errors.New("workflows unavailable")
	}
	return f.Client.List(ctx, list, opts...)
}

func phasesOf(t *testing.T, raw []map[string]any) map[string]any {
	t.Helper()
	got := map[string]any{}
	for _, r := range raw {
		if v, ok := r["workflowPhase"]; ok {
			got[r["name"].(string)] = v
		}
	}
	return got
}
