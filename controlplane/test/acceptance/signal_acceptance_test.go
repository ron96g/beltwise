// Acceptance tests for the intent artifact and artifact-mediated stages (M19, ADR-0121): every work item has a
// `signal` artifact created from its intent, a declared-but-missing input is recorded (never silently assumed), and an
// item flows through a workflow whose stages communicate only through artifacts.
// Registry: acceptance/criteria.yaml (ADR-0100).
package acceptance

import (
	"context"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/agent"
	runtimepkg "github.com/ron96g/beltwise/controlplane/internal/runtime"
)

// AC-M19-1: every work item has a signal artifact created from its intent (title, description, context and source),
// idempotently and owned by the item — the entry artifact of its workflow (ADR-0121 §1).
func TestAC_M19_1_EveryWorkItemHasASignalArtifact(t *testing.T) {
	scheme := testScheme(t)
	item := itemOf("item-1", "wf")
	item.Spec.Title = "Add a healthz endpoint"
	item.Spec.Description = "Expose GET /healthz on the API."
	item.Spec.Context = "The deploy probes need it."
	item.Spec.SourceRef = factoryv1.LocalRef{Name: "github-issues"}
	item.Spec.ExternalRef = &factoryv1.ExternalRef{ID: "42", URL: "https://gh/42"}
	c := testClient(t, scheme, workflowOf("wf", stage("a")), item)
	wi, _ := reconcilers(scheme, c, runtimepkg.NewFake())

	ctx := context.Background()
	key := types.NamespacedName{Name: "item-1", Namespace: "default"}
	if _, err := wi.Reconcile(ctx, ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatal(err)
	}

	// The signal exists, named deterministically, as the `signal` type in the `signal` stage.
	var signal factoryv1.Artifact
	if err := c.Get(ctx, types.NamespacedName{Namespace: "default", Name: "item-1-signal"}, &signal); err != nil {
		t.Fatalf("the item has no signal artifact: %v", err)
	}
	if signal.Spec.ArtifactTypeRef.Name != "signal" {
		t.Fatalf("signal type = %q, want signal", signal.Spec.ArtifactTypeRef.Name)
	}
	if signal.Spec.Stage != "signal" {
		t.Fatalf("signal stage = %q, want signal", signal.Spec.Stage)
	}
	if signal.Spec.WorkItemRef.Name != "item-1" {
		t.Fatalf("signal workItemRef = %+v, want item-1", signal.Spec.WorkItemRef)
	}
	// The content carries the item's intent: title, description, context and source.
	for _, want := range []string{
		"Add a healthz endpoint",
		"Expose GET /healthz on the API.",
		"The deploy probes need it.",
		"github-issues",
		"https://gh/42",
	} {
		if !strings.Contains(signal.Spec.Content, want) {
			t.Fatalf("the signal content does not carry %q:\n%s", want, signal.Spec.Content)
		}
	}
	// Owned by the item, so it is garbage-collected with it.
	if len(signal.OwnerReferences) != 1 || signal.OwnerReferences[0].Kind != "WorkItem" || signal.OwnerReferences[0].Name != "item-1" {
		t.Fatalf("signal ownerReferences = %+v, want the WorkItem", signal.OwnerReferences)
	}

	// Reconciling again creates no duplicate: the signal is stable, never rewritten (ADR-0113 §1).
	for i := 0; i < 3; i++ {
		if _, err := wi.Reconcile(ctx, ctrl.Request{NamespacedName: key}); err != nil {
			t.Fatal(err)
		}
	}
	count := 0
	for _, a := range listArtifacts(t, c) {
		if a.Spec.ArtifactTypeRef.Name == "signal" && a.Spec.WorkItemRef.Name == "item-1" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("signal artifacts = %d, want exactly 1", count)
	}
}

// AC-M19-2: a stage's declared inputs are delivered to the run as files + a short index (the agent reads them), and a
// declared input the item has not produced is recorded as missing, never silently assumed (ADR-0121 §3).
func TestAC_M19_2_MissingDeclaredInputIsRecorded(t *testing.T) {
	scheme := testScheme(t)
	workflow := workflowOf("inputs",
		stage("plan", func(s *factoryv1.StageSpec) {
			s.AgentRef = &factoryv1.LocalRef{Name: "planner"}
			s.Inputs = []string{"signal", "spec"}
		}),
	)
	planner := &factoryv1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "planner", Namespace: "default"},
		Spec:       factoryv1.AgentSpec{Role: "Planning Agent", Prompt: "planner body"},
	}
	c := testClient(t, scheme,
		artifactTypeResource(t, "signal"), artifactTypeResource(t, "spec"),
		workflow, planner, itemOf("item-1", "inputs"))

	dp := runtimepkg.NewFake()
	dp.Done = true
	dp.Result = runtimepkg.RunResult{Status: runtimepkg.RunSucceeded}
	wi, ar := reconcilers(scheme, c, dp)
	ar.Agents = &agent.K8sResolver{Client: c, Namespace: "default"}
	ar.ArtifactTypes = artifactResolver(c)

	drive(t, wi, ar, c, "item-1", reached(factoryv1.WorkItemPhase("Done")))

	// The signal (which the item has) is delivered as a file; the spec (which it has not produced) is not.
	spec, ok := dp.Spec("default", "item-1", "item-1-plan-r1")
	if !ok {
		t.Fatal("the planner run was not started")
	}
	if len(spec.Inputs) != 1 || spec.Inputs[0].Type != "signal" {
		t.Fatalf("delivered inputs = %+v, want exactly the signal", spec.Inputs)
	}

	// The missing input is recorded on the run (a condition), never only a log line.
	var run factoryv1.AgentRun
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: "default", Name: "item-1-plan-r1"}, &run); err != nil {
		t.Fatal(err)
	}
	cond := meta.FindStatusCondition(run.Status.Conditions, "Inputs")
	if cond == nil {
		t.Fatalf("the run does not record the missing input: %+v", run.Status.Conditions)
	}
	if cond.Status != metav1.ConditionFalse || !strings.Contains(cond.Message, "spec") {
		t.Fatalf("missing-input condition = %+v, want False naming spec", cond)
	}
}

// AC-M19-3: an item flows through a workflow whose stages communicate only through artifacts: the plan is produced from
// the signal, the design from the plan, and the implement stage changes the code — each agent reading the upstream
// artifact (ADR-0121 §2). The workflow is the real `factory-e2e` definition, driven by a scripted fake data plane.
func TestAC_M19_3_StagesCommunicateOnlyThroughArtifacts(t *testing.T) {
	scheme := testScheme(t)
	workflow := workflowFromFile(t, "factory-e2e.yaml")
	item := itemOf("item-1", "factory-e2e")
	item.Spec.Title = "Add a healthz endpoint"
	item.Spec.Description = "Expose GET /healthz."

	objs := []client.Object{
		artifactTypeResource(t, "signal"),
		artifactTypeResource(t, "implementation-plan"),
		artifactTypeResource(t, "domain-model"),
		artifactTypeResource(t, "source-code"),
		workflow, item,
		stepAgent("planner", "planner body", "reasoning"),
		stepAgent("architect", "architect body", "reasoning"),
		stepAgent("developer", "developer body", "coding"),
	}
	c := testClient(t, scheme, objs...)

	dp := runtimepkg.NewFake()
	dp.Done = true
	dp.Result = runtimepkg.RunResult{Status: runtimepkg.RunSucceeded, Outcome: "pass"}
	// Each stage's run publishes the artifact the next stage reads (one AgentRun per step).
	dp.Results = map[string]runtimepkg.RunResult{
		"item-1-plan-produce-plan-r1":    {Status: runtimepkg.RunSucceeded, Artifacts: []runtimepkg.Artifact{{Type: "implementation-plan", Format: "json", Content: conformingPlan}}},
		"item-1-design-domain-model-r2":  {Status: runtimepkg.RunSucceeded, Artifacts: []runtimepkg.Artifact{{Type: "domain-model", Format: "markdown", Content: "# Domain model\n"}}},
		"item-1-implement-write-code-r3": {Status: runtimepkg.RunSucceeded, Artifacts: []runtimepkg.Artifact{{Type: "source-code", Format: "git-ref", Content: "refs/heads/main"}}},
	}
	wi, ar := reconcilers(scheme, c, dp)
	ar.Agents = &agent.K8sResolver{Client: c, Namespace: "default"}
	ar.ArtifactTypes = artifactResolver(c)

	got := drive(t, wi, ar, c, "item-1", reached(factoryv1.WorkItemPhase("Done")))
	if got.Status.Phase != factoryv1.WorkItemPhase("Done") {
		t.Fatalf("phase = %q, want Done: stage=%q message=%q", got.Status.Phase, got.Status.Stage, got.Status.Message)
	}

	// The item's entry artifact is its intent.
	if !hasArtifact(t, c, "signal") {
		t.Fatal("the item has no signal entry artifact")
	}

	// What each stage's run read (delivered as files, per ADR-0118 §4).
	read := map[string][]string{}
	content := map[string]string{}
	for _, run := range listAgentRuns(t, c) {
		spec, ok := dp.Spec("default", "item-1", run.Name)
		if !ok {
			t.Fatalf("run %s has no delivered spec", run.Name)
		}
		for _, in := range spec.Inputs {
			read[run.Spec.Stage] = append(read[run.Spec.Stage], in.Type)
			content[run.Spec.Stage+"/"+in.Type] = in.Content
		}
	}

	// plan reads the signal (the item's intent), design reads the plan, implement reads the design and the plan.
	if !contains(read["plan"], "signal") {
		t.Fatalf("plan inputs = %v, want the signal", read["plan"])
	}
	if !contains(read["design"], "implementation-plan") {
		t.Fatalf("design inputs = %v, want the implementation-plan", read["design"])
	}
	if !contains(read["implement"], "domain-model") || !contains(read["implement"], "implementation-plan") {
		t.Fatalf("implement inputs = %v, want the domain-model and the implementation-plan", read["implement"])
	}

	// The upstream artifact's content is what the downstream agent reads (not a prompt): the design reads the plan the
	// plan stage produced.
	if got := content["design/implementation-plan"]; !strings.Contains(got, "risks") {
		t.Fatalf("the design read the wrong implementation-plan content: %q", got)
	}
}
