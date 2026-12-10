// Acceptance tests for the workflow engine and gates.
// Registry: acceptance/criteria.yaml (ADR-0100).
package acceptance

import (
	"context"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/controller"
	runtimepkg "github.com/ron96g/beltwise/controlplane/internal/runtime"
)

func workflowOf(name string, stages ...factoryv1.StageSpec) *factoryv1.Workflow {
	return &factoryv1.Workflow{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"},
		Spec:       factoryv1.WorkflowSpec{Phases: []factoryv1.WorkflowPhase{{Name: "main", Stages: stages}}},
	}
}

func stage(name string, mutate ...func(*factoryv1.StageSpec)) factoryv1.StageSpec {
	s := factoryv1.StageSpec{Name: name}
	for _, m := range mutate {
		m(&s)
	}
	return s
}

func itemOf(name, workflow string) *factoryv1.WorkItem {
	return &factoryv1.WorkItem{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"},
		Spec: factoryv1.WorkItemSpec{
			Title:       name,
			SourceRef:   factoryv1.LocalRef{Name: "manual"},
			WorkflowRef: &factoryv1.LocalRef{Name: workflow},
		},
	}
}

func getItem(t *testing.T, c client.Client, name string) *factoryv1.WorkItem {
	t.Helper()
	var item factoryv1.WorkItem
	if err := c.Get(context.Background(), types.NamespacedName{Name: name, Namespace: "default"}, &item); err != nil {
		t.Fatal(err)
	}
	return &item
}

// drive reconciles the item and every AgentRun until stop(item) holds or the budget is spent.
func drive(t *testing.T, wi *controller.WorkItemReconciler, ar *controller.AgentRunReconciler, c client.Client, name string, stop func(*factoryv1.WorkItem) bool) *factoryv1.WorkItem {
	t.Helper()
	key := types.NamespacedName{Name: name, Namespace: "default"}
	for i := 0; i < 50; i++ {
		if _, err := wi.Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
			t.Fatalf("workitem reconcile: %v", err)
		}
		for _, run := range listAgentRuns(t, c) {
			rn := types.NamespacedName{Name: run.Name, Namespace: "default"}
			if _, err := ar.Reconcile(context.Background(), ctrl.Request{NamespacedName: rn}); err != nil {
				t.Fatalf("agentrun reconcile: %v", err)
			}
		}
		if got := getItem(t, c, name); stop(got) {
			return got
		}
	}
	t.Fatalf("the item did not converge: %+v", getItem(t, c, name).Status)
	return nil
}

func reached(phase factoryv1.WorkItemPhase) func(*factoryv1.WorkItem) bool {
	return func(i *factoryv1.WorkItem) bool { return i.Status.Phase == phase }
}

func atStage(stage string) func(*factoryv1.WorkItem) bool {
	return func(i *factoryv1.WorkItem) bool { return i.Status.Stage == stage }
}

func listAgentRuns(t *testing.T, c client.Client) []factoryv1.AgentRun {
	t.Helper()
	var list factoryv1.AgentRunList
	if err := c.List(context.Background(), &list, client.InNamespace("default")); err != nil {
		t.Fatal(err)
	}
	return list.Items
}

func listApprovals(t *testing.T, c client.Client) []factoryv1.Approval {
	t.Helper()
	var list factoryv1.ApprovalList
	if err := c.List(context.Background(), &list, client.InNamespace("default")); err != nil {
		t.Fatal(err)
	}
	return list.Items
}

func listClarifications(t *testing.T, c client.Client) []factoryv1.Clarification {
	t.Helper()
	var list factoryv1.ClarificationList
	if err := c.List(context.Background(), &list, client.InNamespace("default")); err != nil {
		t.Fatal(err)
	}
	return list.Items
}

func reconcilers(scheme *runtime.Scheme, c client.Client, dp *runtimepkg.Fake) (*controller.WorkItemReconciler, *controller.AgentRunReconciler) {
	return &controller.WorkItemReconciler{Client: c, Scheme: scheme},
		&controller.AgentRunReconciler{Client: c, Scheme: scheme, Provider: dp}
}

// AC-M2-1: the engine walks a workflow's stages in declaration order and the item reaches Done.
func TestAC_M2_1_EngineWalksStages(t *testing.T) {
	scheme := testScheme(t)
	c := testClient(t, scheme, workflowOf("walk", stage("a"), stage("b")), itemOf("item-1", "walk"))
	wi, ar := reconcilers(scheme, c, runtimepkg.NewFake())

	// It must actually reach the second stage, not end at the first.
	if got := drive(t, wi, ar, c, "item-1", atStage("b")); got.Status.Stage != "b" {
		t.Fatalf("stage = %q, want b", got.Status.Stage)
	}
	got := drive(t, wi, ar, c, "item-1", reached(factoryv1.WorkItemPhase("Done")))
	if got.Status.Phase != factoryv1.WorkItemPhase("Done") {
		t.Fatalf("phase = %q, want Done", got.Status.Phase)
	}
}

// AC-M2-2: a human-approval gate creates an Approval and suspends the item; approving it advances.
func TestAC_M2_2_HumanApprovalSuspendsAndResumes(t *testing.T) {
	scheme := testScheme(t)
	workflow := workflowOf("approve",
		stage("plan", func(s *factoryv1.StageSpec) {
			s.Gate = &factoryv1.GateSpec{Type: "human-approval", Approvers: []factoryv1.ApproverSpec{{Role: "owner"}}}
		}),
		stage("build"),
	)
	c := testClient(t, scheme, workflow, itemOf("item-1", "approve"))
	wi, ar := reconcilers(scheme, c, runtimepkg.NewFake())

	got := drive(t, wi, ar, c, "item-1", reached(factoryv1.WorkItemPhase("AwaitingApproval")))
	if got.Status.Phase != factoryv1.WorkItemPhase("AwaitingApproval") {
		t.Fatalf("phase = %q, want AwaitingApproval", got.Status.Phase)
	}
	approvals := listApprovals(t, c)
	if len(approvals) != 1 {
		t.Fatalf("approvals = %d, want 1", len(approvals))
	}

	approvals[0].Spec.Decision = "approve"
	if err := c.Update(context.Background(), &approvals[0]); err != nil {
		t.Fatal(err)
	}

	got = drive(t, wi, ar, c, "item-1", reached(factoryv1.WorkItemPhase("Done")))
	if got.Status.Phase != factoryv1.WorkItemPhase("Done") {
		t.Fatalf("phase = %q, want Done after approval", got.Status.Phase)
	}
}

// AC-M2-3: rejecting an Approval sends the item to the gate's onReject stage.
func TestAC_M2_3_RejectFollowsOnReject(t *testing.T) {
	scheme := testScheme(t)
	workflow := workflowOf("reject",
		stage("plan", func(s *factoryv1.StageSpec) {
			s.Gate = &factoryv1.GateSpec{Type: "human-approval", OnReject: &factoryv1.GateRoute{Next: "revise"}}
		}),
		stage("build"),
		stage("revise"),
	)
	c := testClient(t, scheme, workflow, itemOf("item-1", "reject"))
	wi, ar := reconcilers(scheme, c, runtimepkg.NewFake())

	drive(t, wi, ar, c, "item-1", reached(factoryv1.WorkItemPhase("AwaitingApproval")))
	approvals := listApprovals(t, c)
	if len(approvals) != 1 {
		t.Fatalf("approvals = %d, want 1", len(approvals))
	}
	approvals[0].Spec.Decision = "reject"
	if err := c.Update(context.Background(), &approvals[0]); err != nil {
		t.Fatal(err)
	}

	got := drive(t, wi, ar, c, "item-1", atStage("revise"))
	if got.Status.Stage != "revise" {
		t.Fatalf("stage = %q, want revise", got.Status.Stage)
	}
}

// AC-M2-4: a decision gate routes to the stage named by the outcome the run reported.
func TestAC_M2_4_DecisionRoutesByOutcome(t *testing.T) {
	scheme := testScheme(t)
	workflow := workflowOf("route",
		stage("implement", func(s *factoryv1.StageSpec) {
			s.AgentRef = &factoryv1.LocalRef{Name: "developer"}
			s.Gate = &factoryv1.GateSpec{Type: "decision", Routes: map[string]factoryv1.GateRoute{
				"pass": {Next: "review"},
				"fail": {Next: "fix"},
			}}
		}),
		stage("review"),
		stage("fix"),
	)
	c := testClient(t, scheme, workflow, itemOf("item-1", "route"))

	dataPlane := runtimepkg.NewFake()
	dataPlane.Done = true
	dataPlane.Result = runtimepkg.RunResult{Status: runtimepkg.RunSucceeded, Outcome: "fail"}
	wi, ar := reconcilers(scheme, c, dataPlane)

	got := drive(t, wi, ar, c, "item-1", atStage("fix"))
	if got.Status.Stage != "fix" {
		t.Fatalf("stage = %q, want fix (the run reported fail)", got.Status.Stage)
	}
}

// AC-M2-5: an agent stage creates an AgentRun and the engine waits for it before advancing.
func TestAC_M2_5_AgentStageWaits(t *testing.T) {
	scheme := testScheme(t)
	workflow := workflowOf("agent",
		stage("implement", func(s *factoryv1.StageSpec) { s.AgentRef = &factoryv1.LocalRef{Name: "developer"} }),
		stage("review"),
	)
	c := testClient(t, scheme, workflow, itemOf("item-1", "agent"))
	wi, ar := reconcilers(scheme, c, runtimepkg.NewFake()) // Done = false: the run is in progress

	key := types.NamespacedName{Name: "item-1", Namespace: "default"}
	for i := 0; i < 6; i++ {
		if _, err := wi.Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
			t.Fatal(err)
		}
		for _, run := range listAgentRuns(t, c) {
			rn := types.NamespacedName{Name: run.Name, Namespace: "default"}
			if _, err := ar.Reconcile(context.Background(), ctrl.Request{NamespacedName: rn}); err != nil {
				t.Fatal(err)
			}
		}
	}

	got := getItem(t, c, "item-1")
	if got.Status.Stage != "implement" || got.Status.Phase != factoryv1.WorkItemPhase("Running") {
		t.Fatalf("stage/phase = %q/%q, want implement/Running while the run is in progress", got.Status.Stage, got.Status.Phase)
	}
	if runs := listAgentRuns(t, c); len(runs) != 1 {
		t.Fatalf("agent runs = %d, want exactly 1", len(runs))
	}
}

// AC-M2-6: the engine is idempotent — re-reconciling creates no duplicate AgentRuns or Approvals.
func TestAC_M2_6_EngineIsIdempotent(t *testing.T) {
	scheme := testScheme(t)
	workflow := workflowOf("idem",
		stage("plan", func(s *factoryv1.StageSpec) { s.Gate = &factoryv1.GateSpec{Type: "human-approval"} }),
		stage("build"),
	)
	c := testClient(t, scheme, workflow, itemOf("item-1", "idem"))
	wi, ar := reconcilers(scheme, c, runtimepkg.NewFake())

	drive(t, wi, ar, c, "item-1", reached(factoryv1.WorkItemPhase("AwaitingApproval")))
	// Reconcile several more times at the same stage.
	key := types.NamespacedName{Name: "item-1", Namespace: "default"}
	for i := 0; i < 5; i++ {
		if _, err := wi.Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
			t.Fatal(err)
		}
	}
	if approvals := listApprovals(t, c); len(approvals) != 1 {
		t.Fatalf("approvals = %d, want exactly 1", len(approvals))
	}
}

// AC-M2-7: a run that reports questions creates a Clarification, blocks the item, and answering resumes it.
func TestAC_M2_7_ClarificationBlocksAndResumes(t *testing.T) {
	scheme := testScheme(t)
	workflow := workflowOf("ask",
		stage("triage", func(s *factoryv1.StageSpec) { s.AgentRef = &factoryv1.LocalRef{Name: "developer"} }),
	)
	c := testClient(t, scheme, workflow, itemOf("item-1", "ask"))

	dataPlane := runtimepkg.NewFake()
	dataPlane.Done = true
	dataPlane.Result = runtimepkg.RunResult{Status: runtimepkg.RunSucceeded, Questions: []string{"which environment?"}}
	wi, ar := reconcilers(scheme, c, dataPlane)

	got := drive(t, wi, ar, c, "item-1", reached(factoryv1.WorkItemPhase("Blocked")))
	if got.Status.Phase != factoryv1.WorkItemPhase("Blocked") {
		t.Fatalf("phase = %q, want Blocked", got.Status.Phase)
	}
	clarifications := listClarifications(t, c)
	if len(clarifications) != 1 {
		t.Fatalf("clarifications = %d, want 1", len(clarifications))
	}

	clarifications[0].Spec.Answers = []string{"staging"}
	if err := c.Update(context.Background(), &clarifications[0]); err != nil {
		t.Fatal(err)
	}

	got = drive(t, wi, ar, c, "item-1", reached(factoryv1.WorkItemPhase("Done")))
	if got.Status.Phase != factoryv1.WorkItemPhase("Done") {
		t.Fatalf("phase = %q, want Done after the answer", got.Status.Phase)
	}
}
