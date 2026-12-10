// Acceptance tests for the grown gate model: criteria shown to the approver and role-based approvers (M18, ADR-0117
// §5). Registry: acceptance/criteria.yaml (ADR-0100).
package acceptance

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/transcript"
	"github.com/ron96g/beltwise/controlplane/internal/ui"
)

// AC-M18-2: a gate carries the review criteria shown to the approver and role-based approvers; the Approval it creates
// copies both, and the read-only UI API exposes them (the gate's criteria on the workflow and the approval).
func TestAC_M18_2_GateCriteriaAndRoleApprovers(t *testing.T) {
	scheme := testScheme(t)
	workflow := workflowOf("review",
		stage("design", func(s *factoryv1.StageSpec) {
			s.Gate = &factoryv1.GateSpec{
				Type: "human-approval",
				Approvers: []factoryv1.ApproverSpec{
					{Role: "tech-lead"},
					{Role: "product-owner"},
				},
				Criteria: []string{
					"The design fits the approved specification",
					"No change to approved scope",
				},
			}
		}),
		stage("build"),
	)
	c := testClient(t, scheme, workflow, itemOf("item-1", "review"))
	wi, ar := reconcilers(scheme, c, doneFake())

	got := drive(t, wi, ar, c, "item-1", reached(factoryv1.WorkItemPhase("AwaitingApproval")))
	if got.Status.Phase != factoryv1.WorkItemPhase("AwaitingApproval") {
		t.Fatalf("phase = %q, want AwaitingApproval", got.Status.Phase)
	}

	// The durable Approval carries the criteria and the role-based approvers.
	approvals := listApprovals(t, c)
	if len(approvals) != 1 {
		t.Fatalf("approvals = %d, want 1", len(approvals))
	}
	a := approvals[0]
	if len(a.Spec.Approvers) != 2 || a.Spec.Approvers[0] != "tech-lead" || a.Spec.Approvers[1] != "product-owner" {
		t.Fatalf("approval approvers = %v, want the roles [tech-lead product-owner]", a.Spec.Approvers)
	}
	if len(a.Spec.Criteria) != 2 || a.Spec.Criteria[0] != "The design fits the approved specification" {
		t.Fatalf("approval criteria = %v, want the gate's criteria", a.Spec.Criteria)
	}

	// The read-only UI API exposes the gate's criteria and approvers (on the workflow) and the approval's criteria.
	h := &ui.Handler{Client: c, Recorder: transcript.NewMemory(), Namespace: "default"}
	srv := httptest.NewServer(h)
	defer srv.Close()

	code, body := uiGet(t, srv.URL, "/api/v1/workitems/item-1")
	if code != http.StatusOK {
		t.Fatalf("GET /api/v1/workitems/item-1 = %d, want 200", code)
	}
	var detail ui.ItemDetail
	if err := json.Unmarshal(body, &detail); err != nil {
		t.Fatalf("detail body: %v: %s", err, body)
	}
	if detail.Workflow == nil || len(detail.Workflow.Gates) != 1 {
		t.Fatalf("workflow gates = %+v, want the design gate", detail.Workflow)
	}
	g := detail.Workflow.Gates[0]
	if g.Stage != "design" || g.Type != "human-approval" {
		t.Fatalf("gate = %+v, want design/human-approval", g)
	}
	if len(g.Criteria) != 2 || len(g.Approvers) != 2 || g.Approvers[0] != "tech-lead" {
		t.Fatalf("gate criteria/approvers = %v/%v, want the gate's criteria and roles", g.Criteria, g.Approvers)
	}
	if len(detail.Approvals) != 1 || len(detail.Approvals[0].Criteria) != 2 {
		t.Fatalf("approval summary = %+v, want its criteria exposed", detail.Approvals)
	}
}
