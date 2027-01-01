// Acceptance test for the real planning workflow (M18, ADR-0117 §6): workflows/factory-plan.yaml applies as a v2
// Workflow CR and an item flows through it end to end — classify → triage → plan → spec-review → human plan approval →
// preflight → design → implement (the plan's Units, one at a time) → code-review → verify → ship. The run results are
// scripted by a fake data plane, so every stage produces its declared artifacts and every gate routes. Registry:
// acceptance/criteria.yaml (ADR-0100).
package acceptance

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/agent"
	"github.com/ron96g/beltwise/controlplane/internal/checks"
	"github.com/ron96g/beltwise/controlplane/internal/controller"
	"github.com/ron96g/beltwise/controlplane/internal/ingest"
	"github.com/ron96g/beltwise/controlplane/internal/outbox"
	"github.com/ron96g/beltwise/controlplane/internal/repository"
	runtimepkg "github.com/ron96g/beltwise/controlplane/internal/runtime"
	"github.com/ron96g/beltwise/controlplane/internal/sandboxprofile"
	"github.com/ron96g/beltwise/controlplane/internal/source"
	"github.com/ron96g/beltwise/controlplane/internal/workspace"
)

// planClassification is the classify stage's declared output: a schema-valid classification artifact (ADR-0113 §5).
const planClassification = `{"type":"feature","priority":"P3","labels":["api"],"confidence":0.6}`

// planSpec, planValidationPlan and planImplementationPlan are the plan stage's declared outputs. The plan's one decision is
// optional, so the scripted rounds are not shifted by a decisions Clarification (that flow is AC-M28-1).
const planSpec = "# Specification\n\nIntent, stories and acceptance criteria.\n"
const planValidationPlan = `{"criteria":[{"id":"AC-M18-4","description":"factory-plan runs end to end","checks":["repo-a/unit-tests"]}],` +
	`"checks":["repo-a/unit-tests"]}`
const planImplementationPlan = `{"risks":"Low","decisions":[{"id":"scope","question":"How big?","options":["minimal","full"],` +
	`"recommendation":"minimal","rationale":"Smallest change that proves the flow.","required":false}]}`

// planArtifacts is the plan stage's run result: it reports every declared output (schema-valid).
func planArtifacts() []runtimepkg.Artifact {
	return []runtimepkg.Artifact{
		{Type: "spec", Format: "markdown", Content: planSpec},
		{Type: "units-of-work", Format: "json", Content: unitsManifest},
		{Type: "validation-plan", Format: "json", Content: planValidationPlan},
		{Type: "implementation-plan", Format: "json", Content: planImplementationPlan},
	}
}

// factoryPlanAgents are the agents the workflow names; the run job carries each one's authored prompt (M16).
func factoryPlanAgents() []client.Object {
	names := []string{"triager", "code-researcher", "planner", "reviewer", "architect", "developer", "verifier", "release-manager",
		// ADR-0170: code-review's specialists and judge.
		"security-reviewer", "correctness-reviewer", "design-reviewer", "api-compat-reviewer", "review-judge"}
	out := make([]client.Object, 0, len(names))
	for _, name := range names {
		out = append(out, stepAgent(name, name+" system prompt", "coding"))
	}
	return out
}

// factoryPlanArtifactTypes are the ArtifactType definitions the workflow's stages produce.
func factoryPlanArtifactTypes(t *testing.T) []client.Object {
	t.Helper()
	names := []string{
		"signal", "classification", "research-notes", "triage-decision", "spec", "units-of-work", "validation-plan",
		"implementation-plan", "review-report", "code-review-report", "domain-model", "source-code", "unit-result", "verification-report", "pr-description",
	}
	out := make([]client.Object, 0, len(names))
	for _, name := range names {
		out = append(out, artifactTypeResource(t, name))
	}
	return out
}

// factoryPlanItem is the item the flow drives: a synced GitHub item working on repo-a.
func factoryPlanItem() *factoryv1.WorkItem {
	item := itemOf("item-1", "factory-plan")
	item.Spec.SourceRef = factoryv1.LocalRef{Name: "github-issues"}
	item.Spec.ExternalRef = &factoryv1.ExternalRef{ID: "42", URL: "https://gh/42"}
	item.Spec.RepositoryRefs = []factoryv1.LocalRef{{Name: "repo-a"}}
	return item
}

// factoryPlanRig wires every controller the flow needs over one fake client: the item engine, the workspace, run, and
// check-run controllers, with the outbox and a source so the ship stage can publish.
type factoryPlanRig struct {
	wi *controller.WorkItemReconciler
	ws *controller.WorkspaceReconciler
	ar *controller.AgentRunReconciler
	cr *controller.CheckRunReconciler
	ap *controller.ApprovalReconciler
	// or delivers the publications through a recording pull request publisher (an item finishes only once they are).
	or  *controller.OutboxMessageReconciler
	prs *recordingPRPublisher
	c   client.Client
}

func newFactoryPlanRig(t *testing.T, dp *runtimepkg.Fake, objs ...client.Object) *factoryPlanRig {
	t.Helper()
	return newFactoryPlanRigWith(t, dp,
		&checks.FakeExecutor{Result: &checks.Result{Passed: true, ExitCode: 0, Log: "ok"}},
		t.TempDir(), factoryPlanRepos("make test"), objs...)
}

// factoryPlanRepos is the item's Repository definitions. `repo-a` declares the check the plan's Units name; the check
// command is injectable so a test can run the readiness check through the real check sandbox (AC-M4-5).
func factoryPlanRepos(checkCommand string) map[string]repository.Repository {
	return map[string]repository.Repository{
		"repo-a": {Name: "repo-a", DefaultBranch: "aaaa", Checks: map[string]repository.Check{
			"unit-tests": {Command: checkCommand},
		}},
	}
}

// newFactoryPlanRigWith wires the flow over one fake client with an injectable check executor, mirror root and
// repository definitions, so a test can run the readiness checks through the real bwrap check sandbox (AC-M4-5) or the
// fake executor (the hermetic default).
func newFactoryPlanRigWith(t *testing.T, dp *runtimepkg.Fake, checkExec checks.Executor, mirror string, repos map[string]repository.Repository, objs ...client.Object) *factoryPlanRig {
	t.Helper()
	scheme := testScheme(t)
	c := testClient(t, scheme, objs...)
	sources := &source.MemoryResolver{Sources: map[string]source.Source{
		"github-issues": {Name: "github-issues", Type: "github"},
	}}
	mirrors := &ingest.GitBundleIngest{Root: mirror}
	prs := &recordingPRPublisher{}
	return &factoryPlanRig{
		wi: &controller.WorkItemReconciler{
			Client: c, Scheme: scheme,
			Outbox:       &outbox.StoreOutbox{Client: c},
			Sources:      sources,
			Repositories: &repository.MemoryResolver{Repos: repos},
			// The pull request is merged as soon as the item waits on it (ADR-0161), so the flow ends Done.
			Watchers: mergedWatchers(),
		},
		ws: &controller.WorkspaceReconciler{
			Client: c, Scheme: scheme,
			Resolver: &repository.MemoryResolver{Repos: repos},
			Preparer: &workspace.FakePreparer{Root: t.TempDir()},
		},
		ar: &controller.AgentRunReconciler{
			Client: c, Scheme: scheme,
			Provider:      dp,
			Ingestor:      mirrors,
			Mirror:        mirrors,
			Agents:        &agent.K8sResolver{Client: c, Namespace: "default"},
			ArtifactTypes: artifactResolver(c),
		},
		cr: &controller.CheckRunReconciler{
			Client: c, Scheme: scheme,
			Resolver: &repository.MemoryResolver{Repos: repos},
			// The check runs with the repository's toolchain, resolved from its `sandboxRef` (ADR-0116 §3, ADR-0126).
			SandboxProfiles: &sandboxprofile.K8sResolver{Client: c, Namespace: "default"},
			Executor:        checkExec,
		},
		ap:  &controller.ApprovalReconciler{Client: c, Scheme: scheme},
		or:  &controller.OutboxMessageReconciler{Client: c, Scheme: scheme, Handlers: prHandlers(prs)},
		prs: prs,
		c:   c,
	}
}

// driveFactoryPlan reconciles every controller until the item reaches a terminal phase, approving every gate in turn
// (the human-in-the-loop decisions). It is the level-triggered drive the engine relies on.
func driveFactoryPlan(t *testing.T, rig *factoryPlanRig, name string) *factoryv1.WorkItem {
	t.Helper()
	got := driveFactoryPlanLoop(t, rig, name, 2000, true)
	switch got.Status.Phase {
	case factoryv1.WorkItemPhase("Done"), factoryv1.WorkItemPhase("Failed"), factoryv1.WorkItemPhase("Closed"):
		return got
	}
	t.Fatalf("the factory-plan item did not converge: stage=%q phase=%q message=%q", got.Status.Stage, got.Status.Phase, got.Status.Message)
	return nil
}

// driveFactoryPlanSteps reconciles every controller up to n times, approving gates but leaving decisions to the test.
func driveFactoryPlanSteps(t *testing.T, rig *factoryPlanRig, name string, n int) *factoryv1.WorkItem {
	t.Helper()
	return driveFactoryPlanLoop(t, rig, name, n, false)
}

func driveFactoryPlanLoop(t *testing.T, rig *factoryPlanRig, name string, n int, answerDecisions bool) *factoryv1.WorkItem {
	t.Helper()
	ctx := context.Background()
	key := types.NamespacedName{Name: name, Namespace: "default"}
	for i := 0; i < n; i++ {
		if _, err := rig.wi.Reconcile(ctx, ctrl.Request{NamespacedName: key}); err != nil {
			t.Fatalf("workitem reconcile: %v", err)
		}
		for _, ws := range listWorkspaces(t, rig.c) {
			if _, err := rig.ws.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Name: ws.Name, Namespace: "default"}}); err != nil {
				t.Fatalf("workspace reconcile: %v", err)
			}
		}
		for _, run := range listAgentRuns(t, rig.c) {
			if _, err := rig.ar.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Name: run.Name, Namespace: "default"}}); err != nil {
				t.Fatalf("agentrun reconcile: %v", err)
			}
		}
		for _, cr := range listCheckRuns(t, rig.c) {
			if _, err := rig.cr.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Name: cr.Name, Namespace: "default"}}); err != nil {
				t.Fatalf("checkrun reconcile: %v", err)
			}
		}
		for _, m := range listOutboxMessages(t, rig.c) {
			if _, err := rig.or.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Name: m.Name, Namespace: "default"}}); err != nil {
				t.Fatalf("outbox reconcile: %v", err)
			}
		}
		// The human approves every pending gate; the approval controller mirrors the decision into status, and the engine
		// then advances past the gate.
		for _, a := range listApprovals(t, rig.c) {
			if a.Spec.Decision == "" {
				a.Spec.Decision = "approve"
				if err := rig.c.Update(ctx, &a); err != nil {
					t.Fatalf("approve %s: %v", a.Name, err)
				}
			}
			if _, err := rig.ap.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Name: a.Name, Namespace: "default"}}); err != nil {
				t.Fatalf("approval reconcile: %v", err)
			}
		}
		// The human answers the plan's open decisions with the recommendation (ADR-0139 §1); the planner re-runs.
		for _, cl := range listClarifications(t, rig.c) {
			if !answerDecisions || len(cl.Spec.Decisions) == 0 || len(cl.Spec.DecisionAnswers) > 0 {
				continue
			}
			for _, d := range cl.Spec.Decisions {
				cl.Spec.DecisionAnswers = append(cl.Spec.DecisionAnswers, factoryv1.DecisionAnswer{DecisionID: d.ID, Choice: d.Recommendation})
				cl.Spec.Answers = append(cl.Spec.Answers, d.Recommendation)
			}
			if err := rig.c.Update(ctx, &cl); err != nil {
				t.Fatalf("answer %s: %v", cl.Name, err)
			}
		}
		switch got := getItem(t, rig.c, name); got.Status.Phase {
		case factoryv1.WorkItemPhase("Done"), factoryv1.WorkItemPhase("Failed"), factoryv1.WorkItemPhase("Closed"):
			return got
		}
	}
	return getItem(t, rig.c, name)
}

// scriptedPlanFake is the fake data plane the flow runs against: every run succeeds, the runs that change code export
// the committed bundle (so the item gets a candidate commit), and the runs that must report artifacts or outcomes are
// scripted by name.
func scriptedPlanFake(bundle string) *runtimepkg.Fake {
	f := runtimepkg.NewFake()
	f.Done = true
	f.Result = runtimepkg.RunResult{Status: runtimepkg.RunSucceeded, Outcome: "pass"}
	// Only the implementing runs change code and export a commit; the other stages (classify, triage, plan, the reviews,
	// design, verify) read or produce artifacts only, so they export nothing. That is what makes the item's candidate
	// come from the implement stage — never from a non-code stage — so a later run proving to start from it is a real
	// proof of the chaining (AC-C6-5/AC-C6-6, ADR-0127), not an artefact of every run exporting the same commit.
	f.Export = runtimepkg.Export{}
	export := runtimepkg.Export{Path: bundle, Ref: "refs/heads/main"}
	f.Exports = map[string]runtimepkg.Export{
		"item-1-implement-u1-r7": export,
		"item-1-implement-u2-r7": export,
		"item-1-implement-u1-r9": export,
		"item-1-implement-u2-r9": export,
	}
	f.Results = map[string]runtimepkg.RunResult{
		// classify: the run produces the item's `classification` artifact (its declared output).
		"item-1-classify-auto-classify-r1": {Status: runtimepkg.RunSucceeded, Outcome: "pass",
			Artifacts: []runtimepkg.Artifact{{Type: "classification", Format: "json", Content: planClassification}}},
		// triage: the decision gate routes on the reported outcome.
		"item-1-triage-research-impact-r2": {Status: runtimepkg.RunSucceeded, Outcome: "pass",
			Artifacts: []runtimepkg.Artifact{{Type: "research-notes", Format: "markdown", Content: "# Research\nAffected: repo-a.\n"}}},
		"item-1-triage-triage-signal-r2": {Status: runtimepkg.RunSucceeded, Outcome: "accept",
			Artifacts: []runtimepkg.Artifact{{Type: "triage-decision", Format: "yaml", Content: "outcome: accept\n"}}},
		// plan: the run produces every declared output (schema-validated).
		"item-1-plan-produce-plan-r3": {Status: runtimepkg.RunSucceeded, Outcome: "pass", Artifacts: planArtifacts()},
		// spec-review / code-review: the reviews approve, so the loop does not fire and the human gate is reached.
		"item-1-spec-review-ai-plan-review-r4": {Status: runtimepkg.RunSucceeded, Outcome: "approve",
			Artifacts: []runtimepkg.Artifact{{Type: "review-report", Format: "markdown", Content: "# Plan review\nApproved.\n"}}},
		"item-1-design-domain-model-r6": {Status: runtimepkg.RunSucceeded, Outcome: "pass",
			Artifacts: []runtimepkg.Artifact{{Type: "domain-model", Format: "markdown", Content: "# Domain model\n"}}},
		// implement: the plan's Units, one at a time — each attempt reports its unit-result.
		"item-1-implement-u1-r7": unitRunResult("u1", "o1"),
		"item-1-implement-u2-r7": unitRunResult("u2", "o2"),
		"item-1-code-review-ai-code-review-r8": {Status: runtimepkg.RunSucceeded, Outcome: "approve",
			Artifacts: []runtimepkg.Artifact{{Type: "code-review-report", Format: "json", Content: `{"verdict":"approve","summary":"The candidate implements the approved plan.","findings":[]}`}}},
		// verify: the run reports pass, feeding the verified-checks gate.
		"item-1-verify-verify-against-spec-r9": {Status: runtimepkg.RunSucceeded, Outcome: "pass",
			Artifacts: []runtimepkg.Artifact{{Type: "verification-report", Format: "json", Content: verifiedReport}}},
	}
	// Loop re-entries (a changes-requested review redoes implement, code-review, verify and ship) get the same
	// schema-valid outputs.
	verify := runtimepkg.RunResult{Status: runtimepkg.RunSucceeded, Outcome: "pass",
		Artifacts: []runtimepkg.Artifact{{Type: "verification-report", Format: "json", Content: verifiedReport}}}
	describe := runtimepkg.RunResult{Status: runtimepkg.RunSucceeded, Outcome: "pass",
		Artifacts: []runtimepkg.Artifact{{Type: "pr-description", Format: "json", Content: planPRDescription}}}
	for round := 10; round <= 16; round++ {
		if round%2 == 1 {
			f.Results[fmt.Sprintf("item-1-verify-verify-against-spec-r%d", round)] = verify
		} else {
			f.Results[fmt.Sprintf("item-1-ship-describe-change-r%d", round)] = describe
		}
	}
	return f
}

// planPRDescription is a schema-valid pr-description artifact for the scripted ship runs.
const planPRDescription = `{"title":"Implement the approved plan","what":"It implements the approved plan.",` +
	`"why":"The work item asked for it.","how":"By implementing the units.","tests":"Unit tests pass.",` +
	`"risk":"Low; it is additive."}`

// drivePlanEndToEnd builds the real `factory-plan` workflow with its agents and artifact types over a scripted fake
// data plane and drives the item to a terminal phase. It returns the rig, the item and the exported commit.
func drivePlanEndToEnd(t *testing.T) (*factoryPlanRig, *factoryv1.WorkItem, string) {
	t.Helper()
	bundle, head := m4Bundle(t)
	workflow := workflowFromFile(t, "factory-plan.yaml")
	objs := []client.Object{workflow, factoryPlanItem()}
	objs = append(objs, factoryPlanArtifactTypes(t)...)
	objs = append(objs, factoryPlanAgents()...)
	rig := newFactoryPlanRig(t, scriptedPlanFake(bundle), objs...)
	return rig, driveFactoryPlan(t, rig, "item-1"), head
}

// AC-M18-4: workflows/factory-plan.yaml applies as a v2 Workflow CR and an item flows through it end to end — each
// stage runs its steps, the plan pauses for human approval, the Units are implemented one at a time, and the item
// reaches Done with its artifacts, approvals and the ship stage's publish effect.
func TestAC_M18_4_FactoryPlanRunsEndToEnd(t *testing.T) {
	rig, got, head := drivePlanEndToEnd(t)

	// The item ran the whole workflow and finished at the last stage.
	if got.Status.Phase != factoryv1.WorkItemPhase("Done") {
		t.Fatalf("phase = %q, want Done: stage=%q message=%q", got.Status.Phase, got.Status.Stage, got.Status.Message)
	}
	if got.Status.Stage != "await-feedback" {
		t.Fatalf("stage = %q, want await-feedback (the PR was merged)", got.Status.Stage)
	}

	// Every stage ran its declared steps, in order (one AgentRun per step); the implement stage ran the plan's Units.
	wantRuns := []string{
		"item-1-classify-auto-classify-r1",
		"item-1-triage-research-impact-r2",
		"item-1-triage-triage-signal-r2",
		"item-1-plan-produce-plan-r3",
		"item-1-spec-review-ai-plan-review-r4",
		"item-1-design-domain-model-r6",
		"item-1-implement-u1-r7",
		"item-1-implement-u2-r7",
		// ADR-0170: four specialist branches, then the judge.
		"item-1-code-review-specialist-review-security-r8",
		"item-1-code-review-specialist-review-correctness-r8",
		"item-1-code-review-specialist-review-design-r8",
		"item-1-code-review-specialist-review-api-compat-r8",
		"item-1-code-review-ai-code-review-r8",
		"item-1-verify-verify-against-spec-r9",
		"item-1-ship-describe-change-r10", // ADR-0166
	}
	started := startedRuns(t, rig)
	for _, name := range wantRuns {
		if !started[name] {
			t.Fatalf("run %q was never started; started: %v", name, started)
		}
	}
	if n := len(listAgentRuns(t, rig.c)); n != len(wantRuns) {
		t.Fatalf("agent runs = %d, want %d (one per step)", n, len(wantRuns))
	}
	// The Unit runs carry the implement step's agent (the stage declares it on its step, not the stage), so the data
	// plane gets an agent job for every Unit instead of failing with "no agent was delivered" (AC-M17-5).
	byName := map[string]factoryv1.AgentRun{}
	for _, run := range listAgentRuns(t, rig.c) {
		byName[run.Name] = run
	}
	for _, tc := range []struct{ name, unit string }{
		{"item-1-implement-u1-r7", "u1"},
		{"item-1-implement-u2-r7", "u2"},
	} {
		name := tc.name
		run, ok := byName[name]
		if !ok {
			t.Fatalf("unit run %q did not start", name)
		}
		if run.Spec.AgentRef.Name != "developer" {
			t.Fatalf("unit run %s agentRef = %q, want developer (the implement step's agent)", name, run.Spec.AgentRef.Name)
		}
		spec, ok := rig.ar.Provider.(*runtimepkg.Fake).Spec("default", "item-1", name)
		if !ok || spec.Agent.ID != "developer" {
			t.Fatalf("unit run %s job agent = %+v, want the developer agent", name, spec.Agent)
		}
		// The Unit run job carries the item's repositories, so the agent knows the resource name to use in a
		// readiness-check identity (AC-M19-6) — never inventing one from the checkout.
		if len(spec.Repositories) != 1 || spec.Repositories[0] != "repo-a" {
			t.Fatalf("unit run %s job repositories = %v, want [repo-a]", name, spec.Repositories)
		}
		// The Unit run job's task names the Unit it implements (and its obligations), so the agent publishes a
		// unit-result naming exactly this run's Unit — never the first Unit in the delivered manifest (AC-M15-5), and
		// every Unit in the multi-Unit plan reaches readiness.
		if !strings.Contains(spec.Task.User, `"`+tc.unit+`"`) {
			t.Fatalf("unit run %s task = %q, want it to name its own Unit %q", name, spec.Task.User, tc.unit)
		}
	}
	if got.Status.CandidateCommit != head {
		t.Fatalf("candidateCommit = %q, want the exported commit %q", got.Status.CandidateCommit, head)
	}

	// The second Unit started from the first Unit's exported commit — the code U1 produced — so a multi-Unit plan
	// builds up instead of every Unit reproducing the pinned base (the live bug: U2 checked out `63bfc15`, ADR-0127).
	u2Job, ok := scriptedPlanFakeSpec(t, rig, "item-1-implement-u2-r7")
	if !ok {
		t.Fatal("the U2 run was not started")
	}
	if len(u2Job.Seeds) != 1 || u2Job.Seeds[0].Commit != head {
		t.Fatalf("U2 run seed = %+v, want U1's exported commit %q (not the pinned base)", u2Job.Seeds, head)
	}

	// The code-review run started its checkout from the implementer's candidate commit — the code that was written —
	// not the pinned base, so the reviewer could see the change (AC-C6-5, ADR-0127). Before the fix the review checked
	// out the base, could not see the implementer's exported commit, and requested changes on code it never saw.
	reviewJob, ok := scriptedPlanFakeSpec(t, rig, "item-1-code-review-ai-code-review-r8")
	if !ok {
		t.Fatal("the code-review run was not started")
	}
	if len(reviewJob.Seeds) != 1 || reviewJob.Seeds[0].Commit != head {
		t.Fatalf("code-review run seed = %+v, want the implementer's candidate %q (not the pinned base)", reviewJob.Seeds, head)
	}

	// The plan's typed artifacts were produced and recorded, each owned by the item.
	for _, typ := range []string{"spec", "units-of-work", "validation-plan", "implementation-plan", "review-report", "code-review-report", "domain-model", "unit-result", "verification-report"} {
		if !hasArtifact(t, rig.c, typ) {
			t.Fatalf("the item produced no %q artifact", typ)
		}
	}
	// The unit-result names the plan's Units.
	units := map[string]bool{}
	for _, a := range listArtifacts(t, rig.c) {
		if a.Spec.ArtifactTypeRef.Name != "unit-result" {
			continue
		}
		var body struct {
			Unit    string `json:"unit"`
			Outcome string `json:"outcome"`
		}
		if err := json.Unmarshal([]byte(a.Spec.Content), &body); err != nil {
			t.Fatalf("unit-result is not JSON: %v", err)
		}
		units[body.Unit] = body.Outcome == "complete"
	}
	if !units["u1"] || !units["u2"] {
		t.Fatalf("unit-results = %v, want u1 and u2 complete", units)
	}

	// The four human/review gates each suspended the item and were approved: spec-review, design, code-review, ship.
	approvals := listApprovals(t, rig.c)
	if len(approvals) != 4 {
		t.Fatalf("approvals = %d, want 4 (spec-review, design, code-review, ship)", len(approvals))
	}
	stages := map[string]bool{}
	for _, a := range approvals {
		if a.Spec.Decision != "approve" || a.Status.Phase != "Approved" {
			t.Fatalf("approval %s = %+v, want Approved", a.Name, a.Status)
		}
		stages[a.Spec.Stage] = true
	}
	for _, stage := range []string{"spec-review", "design", "code-review", "ship"} {
		if !stages[stage] {
			t.Fatalf("no approval at stage %q; got %v", stage, stages)
		}
	}

	// The plan's Units were proven by readiness checks, and the verify stage ran its check.
	crs := map[string]factoryv1.CheckRun{}
	for _, cr := range listCheckRuns(t, rig.c) {
		crs[cr.Name] = cr
	}
	for _, name := range []string{"item-1-implement-u1-repo-a-unit-tests-r7", "item-1-implement-u2-repo-a-unit-tests-r7", "item-1-verify-r9"} {
		cr, ok := crs[name]
		if !ok {
			t.Fatalf("check run %q did not run; got %v", name, crs)
		}
		if cr.Status.Phase != factoryv1.CheckRunSucceeded || cr.Status.Result != factoryv1.CheckPass {
			t.Fatalf("check %s = %+v, want Succeeded/pass", name, cr.Status)
		}
	}
	if got.Status.LastCheck == nil || got.Status.LastCheck.Result != factoryv1.CheckPass {
		t.Fatalf("lastCheck = %+v, want the verify stage's pass", got.Status.LastCheck)
	}

	// The ship stage published a draft pull request from the exported commit (through the outbox, rule 7).
	msgs := listOutboxMessages(t, rig.c)
	if len(msgs) != 1 || msgs[0].Spec.Action != "publish-pr" {
		t.Fatalf("outbox messages = %+v, want one publish-pr", msgs)
	}
	var payload struct {
		Head  string `json:"head"`
		Draft bool   `json:"draft"`
	}
	if err := json.Unmarshal(msgs[0].Spec.Payload.Raw, &payload); err != nil {
		t.Fatalf("publish payload: %v", err)
	}
	if payload.Head != head || !payload.Draft {
		t.Fatalf("publish payload = %+v, want head=%q draft=true", payload, head)
	}
}

// TestAC_C6_5_FactoryPlanCodeReviewSeesTheImplementer drives the real `factory-plan` workflow with a code review that
// first requests changes: each review run starts its checkout from the implementer's candidate commit (so it can see
// the code that was written), the item re-implements from that candidate, and the second review approves — the item
// reaches Done instead of looping to its limit on an unchanged base (the live bug; AC-C6-5, ADR-0127).
func TestAC_C6_5_FactoryPlanCodeReviewSeesTheImplementer(t *testing.T) {
	bundle, head := m4Bundle(t)
	workflow := workflowFromFile(t, "factory-plan.yaml")
	objs := []client.Object{workflow, factoryPlanItem()}
	objs = append(objs, factoryPlanArtifactTypes(t)...)
	objs = append(objs, factoryPlanAgents()...)

	dp := scriptedPlanFake(bundle)
	// The first code review requests changes (the loop fires): the item re-implements (round 9) and the second review
	// (round 10) approves. The re-implement's Units and the second review are scripted too.
	dp.Results["item-1-code-review-ai-code-review-r8"] = runtimepkg.RunResult{Status: runtimepkg.RunSucceeded, Outcome: "changes-requested",
		Artifacts: []runtimepkg.Artifact{{Type: "code-review-report", Format: "json", Content: `{"verdict":"changes-requested","summary":"The candidate misses an approved behaviour.","findings":[{"severity":"blocking","path":"a.go","message":"missing the behaviour","fix":"add it"}]}`}}}
	dp.Results["item-1-implement-u1-r9"] = unitRunResult("u1", "o1")
	dp.Results["item-1-implement-u2-r9"] = unitRunResult("u2", "o2")
	dp.Results["item-1-code-review-ai-code-review-r10"] = runtimepkg.RunResult{Status: runtimepkg.RunSucceeded, Outcome: "approve",
		Artifacts: []runtimepkg.Artifact{{Type: "code-review-report", Format: "json", Content: `{"verdict":"approve","summary":"The candidate implements the approved plan.","findings":[]}`}}}

	rig := newFactoryPlanRig(t, dp, objs...)
	got := driveFactoryPlan(t, rig, "item-1")
	if got.Status.Phase != factoryv1.WorkItemPhase("Done") {
		t.Fatalf("phase = %q, want Done (the review must see the code, not loop to its limit): stage=%q message=%q",
			got.Status.Phase, got.Status.Stage, got.Status.Message)
	}

	// Both code reviews started from the implementer's candidate commit, so each could see the code that was written —
	// never the pinned base.
	for _, name := range []string{"item-1-code-review-ai-code-review-r8", "item-1-code-review-ai-code-review-r10"} {
		spec, ok := scriptedPlanFakeSpec(t, rig, name)
		if !ok {
			t.Fatalf("the review run %q was not started", name)
		}
		if len(spec.Seeds) != 1 || spec.Seeds[0].Commit != head {
			t.Fatalf("%s seed = %+v, want the implementer's candidate %q", name, spec.Seeds, head)
		}
	}
}

// TestAC_M15_6_FactoryPlanNoOpReImplementBecomesReady drives the real `factory-plan` workflow where the code review
// requests changes, the re-implement changes nothing (the code was already in the candidate, so those runs export no
// bundle — ADR-0122 §2), and the Unit readiness checks still run — against each run's base commit (the candidate), not
// the empty export — so the re-implemented Units become ready and the item converges to Done instead of spinning on a
// readiness check that has no commit (the live bug; AC-M15-6, ADR-0114 §3, ADR-0128).
func TestAC_M15_6_FactoryPlanNoOpReImplementBecomesReady(t *testing.T) {
	bundle, head := m4Bundle(t)
	workflow := workflowFromFile(t, "factory-plan.yaml")
	objs := []client.Object{workflow, factoryPlanItem()}
	objs = append(objs, factoryPlanArtifactTypes(t)...)
	objs = append(objs, factoryPlanAgents()...)

	dp := scriptedPlanFake(bundle)
	// The first code review requests changes (the loop fires); the item re-implements (round 9) and the second review
	// (round 10) approves.
	dp.Results["item-1-code-review-ai-code-review-r8"] = runtimepkg.RunResult{Status: runtimepkg.RunSucceeded, Outcome: "changes-requested",
		Artifacts: []runtimepkg.Artifact{{Type: "code-review-report", Format: "json", Content: `{"verdict":"changes-requested","summary":"The candidate misses an approved behaviour.","findings":[{"severity":"blocking","path":"a.go","message":"missing the behaviour","fix":"add it"}]}`}}}
	dp.Results["item-1-implement-u1-r9"] = unitRunResult("u1", "o1")
	dp.Results["item-1-implement-u2-r9"] = unitRunResult("u2", "o2")
	dp.Results["item-1-code-review-ai-code-review-r10"] = runtimepkg.RunResult{Status: runtimepkg.RunSucceeded, Outcome: "approve",
		Artifacts: []runtimepkg.Artifact{{Type: "code-review-report", Format: "json", Content: `{"verdict":"approve","summary":"The candidate implements the approved plan.","findings":[]}`}}}
	// The re-implement changes nothing: the code is already in the candidate, so those runs export no bundle
	// (ADR-0122 §2). Before the fix their Unit readiness checks had an empty commit and the item spun.
	delete(dp.Exports, "item-1-implement-u1-r9")
	delete(dp.Exports, "item-1-implement-u2-r9")

	// The check executor refuses an empty commit (as the real one cannot run against one), so the test proves the
	// re-implement's readiness check genuinely has a commit to run against — not just that the item converges.
	rig := newFactoryPlanRigWith(t, dp, &checks.FakeExecutor{RequireCommit: true}, t.TempDir(), factoryPlanRepos("make test"), objs...)
	got := driveFactoryPlan(t, rig, "item-1")
	if got.Status.Phase != factoryv1.WorkItemPhase("Done") {
		t.Fatalf("phase = %q, want Done (a no-op re-implement must still become ready): stage=%q message=%q",
			got.Status.Phase, got.Status.Stage, got.Status.Message)
	}

	// The re-implemented Units' readiness checks ran against the run's base commit — the candidate the no-op run worked
	// on — never the empty export, so the Units became ready and the item advanced.
	crs := map[string]factoryv1.CheckRun{}
	for _, cr := range listCheckRuns(t, rig.c) {
		crs[cr.Name] = cr
	}
	for _, name := range []string{"item-1-implement-u1-repo-a-unit-tests-r9", "item-1-implement-u2-repo-a-unit-tests-r9"} {
		cr, ok := crs[name]
		if !ok {
			t.Fatalf("readiness check %q did not run; got %v", name, crs)
		}
		if cr.Spec.Commit != head {
			t.Fatalf("readiness check %s commit = %q, want the run's base commit %q (the candidate)", name, cr.Spec.Commit, head)
		}
		if cr.Status.Phase != factoryv1.CheckRunSucceeded || cr.Status.Result != factoryv1.CheckPass {
			t.Fatalf("readiness check %s = %+v, want Succeeded/pass", name, cr.Status)
		}
	}
}

// AC-M19-5: the classify step produces a schema-valid `classification` artifact as its declared output, and the triage
// step reads it as an input — so triage is grounded in the classification, not a `WorkItem.status` field (ADR-0113 §5).
func TestAC_M19_5_ClassifyStepProducesClassificationArtifact(t *testing.T) {
	rig, got, _ := drivePlanEndToEnd(t)
	if got.Status.Phase != factoryv1.WorkItemPhase("Done") {
		t.Fatalf("phase = %q, want Done: stage=%q message=%q", got.Status.Phase, got.Status.Stage, got.Status.Message)
	}

	// The classify stage's run produced the classification artifact: schema-valid (a json type, validated against the
	// ArtifactType's JSON Schema by the controller), in the classify stage, produced by the classify run.
	arts := listArtifacts(t, rig.c)
	var classification *factoryv1.Artifact
	for i := range arts {
		if arts[i].Spec.ArtifactTypeRef.Name == "classification" {
			classification = &arts[i]
		}
	}
	if classification == nil {
		t.Fatal("the classify stage produced no classification artifact")
	}
	if classification.Spec.Stage != "classify" {
		t.Fatalf("classification stage = %q, want classify", classification.Spec.Stage)
	}
	if classification.Spec.ProducedBy == nil || classification.Spec.ProducedBy.Name != "item-1-classify-auto-classify-r1" {
		t.Fatalf("classification producedBy = %+v, want the classify run", classification.Spec.ProducedBy)
	}
	var body struct {
		Type     string `json:"type"`
		Priority string `json:"priority"`
	}
	if err := json.Unmarshal([]byte(classification.Spec.Content), &body); err != nil {
		t.Fatalf("classification is not JSON: %v", err)
	}
	if body.Type != "feature" || body.Priority != "P3" {
		t.Fatalf("classification = %+v, want feature/P3", body)
	}

	// The triage step read the classification (its declared input), so the triage is grounded in it.
	spec, ok := scriptedPlanFakeSpec(t, rig, "item-1-triage-triage-signal-r2")
	if !ok {
		t.Fatal("the triage-signal run was not started")
	}
	if !inputDelivered(spec, "classification") {
		t.Fatalf("triage-signal inputs = %+v, want the classification artifact", spec.Inputs)
	}
}

// scriptedPlanFakeSpec returns the run job the fake data plane recorded for a run, so a test can assert what the
// control plane delivered to it (e.g. the classify stage's classification artifact).
func scriptedPlanFakeSpec(t *testing.T, rig *factoryPlanRig, run string) (runtimepkg.RunSpec, bool) {
	t.Helper()
	return rig.ar.Provider.(*runtimepkg.Fake).Spec("default", "item-1", run)
}

// inputDelivered reports whether the run job delivered an input of the given artifact type.
func inputDelivered(spec runtimepkg.RunSpec, typ string) bool {
	for _, in := range spec.Inputs {
		if in.Type == typ {
			return true
		}
	}
	return false
}

// startedRuns returns which run names the fake data plane actually started.
func startedRuns(t *testing.T, rig *factoryPlanRig) map[string]bool {
	t.Helper()
	started := map[string]bool{}
	for _, name := range rig.ar.Provider.(*runtimepkg.Fake).StartedRuns("default", "item-1") {
		started[name] = true
	}
	return started
}

// TestAC_M18_4_FactoryPlanAppliesAsACR proves the definition applies as a v2 Workflow CR in the API (the field set is
// exactly the v2 schema: phases → stages → steps, gate criteria/roles, loop, unitExecution and publish). It decodes
// strictly — so a stray v1-shaped field fails instead of being silently dropped — and applies the definition to a real
// API server (envtest) with strict field validation, so the CRD genuinely admits it and every declared field round-trips.
func TestAC_M18_4_FactoryPlanAppliesAsACR(t *testing.T) {
	path := filepath.Join(definitionsRoot, "workflows", "factory-plan.yaml")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	// (a) Strict decode: an unknown (e.g. v1-shaped) field is an error, so the definition matches the v2 schema.
	var strict factoryv1.Workflow
	if err := yaml.UnmarshalStrict(data, &strict); err != nil {
		t.Fatalf("factory-plan.yaml does not decode strictly to the v2 Workflow schema: %v", err)
	}
	if strict.Spec.UnitExecution == nil || strict.Spec.UnitExecution.Stage != "implement" {
		t.Fatalf("unitExecution = %+v, want the implement stage", strict.Spec.UnitExecution)
	}
	stages := map[string]factoryv1.StageSpec{}
	var order []string
	for _, phase := range strict.Spec.Phases {
		for _, st := range phase.Stages {
			stages[st.Name] = st
			order = append(order, st.Name)
		}
	}
	want := []string{"classify", "triage", "plan", "spec-review", "preflight", "design", "implement", "code-review", "verify", "ship", "await-feedback", "triage-feedback", "address-feedback", "feedback-review", "feedback-verify"}
	if len(order) != len(want) {
		t.Fatalf("stages = %v, want %v", order, want)
	}
	for i := range want {
		if order[i] != want[i] {
			t.Fatalf("stage %d = %q, want %q (order = %v)", i, order[i], want[i], order)
		}
	}
	// The rich v2 fields decoded: a stage loop, gate criteria and role approvers, and the ship publish effect.
	if sr := stages["spec-review"]; sr.Loop == nil || sr.Loop.Goto != "plan" || sr.Loop.MaxAttempts != 1 {
		t.Fatalf("spec-review loop = %+v, want goto plan maxAttempts 1", sr.Loop)
	}
	if sr := stages["spec-review"]; sr.Gate == nil || len(sr.Gate.Criteria) == 0 || len(sr.Gate.Approvers) == 0 || sr.Gate.Approvers[0].Role == "" {
		t.Fatalf("spec-review gate = %+v, want criteria and role approvers", sr.Gate)
	}
	if ship := stages["ship"]; ship.Publish == nil || len(ship.Publish.Effects) != 2 ||
		ship.Publish.Effects[0].Type != "pullRequest" || !ship.Publish.Effects[0].Draft {
		t.Fatalf("ship publish = %+v, want a draft pull request effect", ship.Publish)
	}

	// (b) A real API server (envtest): the CRD admits the definition with strict field validation (an unknown field
	// would be rejected) and the declared fields survive the round-trip — the fake client validates neither.
	c := definitionClient(t)
	applyWorkflowStrict(t, c, path)
	got := getUnstructured(t, c, "Workflow", "factory-plan")
	var round factoryv1.Workflow
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(got.Object, &round); err != nil {
		t.Fatalf("the applied Workflow did not convert back to the typed spec: %v", err)
	}
	if round.Spec.UnitExecution == nil || round.Spec.UnitExecution.Stage != "implement" {
		t.Fatalf("spec.unitExecution did not round-trip: %+v", round.Spec.UnitExecution)
	}
	var rorder []string
	rstages := map[string]factoryv1.StageSpec{}
	for _, phase := range round.Spec.Phases {
		for _, st := range phase.Stages {
			rorder = append(rorder, st.Name)
			rstages[st.Name] = st
		}
	}
	if len(rorder) != len(want) {
		t.Fatalf("the applied Workflow's stages = %v, want %v", rorder, want)
	}
	for i := range want {
		if rorder[i] != want[i] {
			t.Fatalf("applied stage %d = %q, want %q", i, rorder[i], want[i])
		}
	}
	// A nested v2 field (the spec-review gate's criteria) survived: nothing is pruned by the CRD.
	if sr := rstages["spec-review"]; sr.Gate == nil || len(sr.Gate.Criteria) == 0 {
		t.Fatalf("the applied Workflow pruned the spec-review gate criteria: %+v", sr.Gate)
	}
}

// applyWorkflowStrict applies a Workflow definition with strict field validation, so an unknown field is rejected by the
// API server rather than silently pruned.
func applyWorkflowStrict(t *testing.T, c client.Client, path string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var u unstructured.Unstructured
	if err := yaml.Unmarshal(data, &u.Object); err != nil {
		t.Fatalf("decode %s: %v", path, err)
	}
	u.SetNamespace("default")
	if err := c.Create(context.Background(), &u, client.FieldValidation(metav1.FieldValidationStrict)); err != nil {
		t.Fatalf("apply Workflow %s strictly: %v", path, err)
	}
}

// sandboxProfileResource is a SandboxProfile definition CR with the given plain env, the repository's toolchain
// environment the check sandbox must apply (ADR-0116 §3, ADR-0126).
func sandboxProfileResource(name string, env map[string]string) *factoryv1.SandboxProfile {
	return &factoryv1.SandboxProfile{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"},
		Spec:       factoryv1.SandboxProfileSpec{Env: env},
	}
}

// AC-M4-5: the end-to-end `factory-plan` readiness check runs the repository's language runtime inside the check
// sandbox. The item's Unit readiness checks (and the verify stage's check) run `node` and read the repository's
// SandboxProfile env; the checks pass and the item advances past `implement` to Done. Before the fix the check sandbox
// had only /usr/bin:/bin, `node` was not found (exit 127), and the readiness check failed — the item never left
// `implement`.
func TestAC_M4_5_FactoryPlanReadinessCheckRunsInTheCheckSandbox(t *testing.T) {
	requireBwrap(t)
	node := nodePath(t)

	bundle, _ := m4Bundle(t)
	workflow := workflowFromFile(t, "factory-plan.yaml")
	objs := []client.Object{workflow, factoryPlanItem()}
	objs = append(objs, factoryPlanArtifactTypes(t)...)
	objs = append(objs, factoryPlanAgents()...)
	// The repository names a sandbox profile whose plain env the check must see (ADR-0116 §3, ADR-0126).
	objs = append(objs, sandboxProfileResource("node-build", map[string]string{"GOTOOLCHAIN": "go1.26.11"}))

	mirror := t.TempDir()
	exec := &checks.BwrapExecutor{Root: mirror, Node: node,
		Binds: []string{filepath.Dir(node), filepath.Dir(filepath.Dir(node))}}
	repos := map[string]repository.Repository{
		"repo-a": {Name: "repo-a", DefaultBranch: "aaaa", SandboxRef: "node-build",
			Checks: map[string]repository.Check{"unit-tests": {Command: `node --version && test "$GOTOOLCHAIN" = go1.26.11`}}},
	}
	rig := newFactoryPlanRigWith(t, scriptedPlanFake(bundle), exec, mirror, repos, objs...)

	got := driveFactoryPlan(t, rig, "item-1")
	if got.Status.Phase != factoryv1.WorkItemPhase("Done") || got.Status.Stage != "await-feedback" {
		t.Fatalf("phase/stage = %q/%q, want Done/await-feedback (the readiness check passed and the item advanced past implement)",
			got.Status.Phase, got.Status.Stage)
	}

	// The Unit readiness checks and the verify check ran the repository's runtime in the check sandbox and passed.
	crs := map[string]factoryv1.CheckRun{}
	for _, cr := range listCheckRuns(t, rig.c) {
		crs[cr.Name] = cr
	}
	for _, name := range []string{
		"item-1-implement-u1-repo-a-unit-tests-r7",
		"item-1-implement-u2-repo-a-unit-tests-r7",
		"item-1-verify-r9",
	} {
		cr, ok := crs[name]
		if !ok {
			t.Fatalf("check run %q did not run; got %v", name, crs)
		}
		if cr.Status.Phase != factoryv1.CheckRunSucceeded || cr.Status.Result != factoryv1.CheckPass {
			t.Fatalf("check %s = %+v, want Succeeded/pass (node found + profile env present)", name, cr.Status)
		}
	}
}

// verifiedReport is a conforming verification-report (ADR-0159).
const verifiedReport = `{"commit":"3f9c2ab","outcome":"pass","evidenceSummary":"every check passed",` +
	`"criteria":[{"id":"AC1","status":"verified","evidence":"controlplane/build passed"}],"gaps":[]}`
