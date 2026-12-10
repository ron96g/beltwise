// Acceptance tests for the Units increment: the engine implements the plan's Units one at a time, each proven by its
// unit-result and readiness check, and leaves the stage only when every Unit is ready (ADR-0114).
// Registry: acceptance/criteria.yaml (ADR-0100).
package acceptance

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/agent"
	"github.com/ron96g/beltwise/controlplane/internal/checks"
	runtimepkg "github.com/ron96g/beltwise/controlplane/internal/runtime"
)

// unitsManifest is a two-Unit manifest: u2 depends on u1, so the engine must implement u1 first.
const unitsManifest = `{"units":[
 {"id":"u1","title":"First slice","dependsOn":[],"criteria":["AC-1"],"obligations":[{"id":"o1","description":"it works","checks":["repo-a/unit-tests"]}]},
 {"id":"u2","title":"Second slice","dependsOn":["u1"],"criteria":["AC-2"],"obligations":[{"id":"o2","description":"it still works","checks":["repo-a/unit-tests"]}]}
]}`

// unitResult is a schema-valid unit-result for a Unit.
func unitResult(unit, obligation string) string {
	return `{"unit":"` + unit + `","outcome":"complete","obligations":[{"id":"` + obligation + `","status":"done","evidence":["a.go"]}]}`
}

// unitRunResult is the fake data plane's result for a Unit attempt: it succeeds and reports its unit-result.
func unitRunResult(unit, obligation string) runtimepkg.RunResult {
	return runtimepkg.RunResult{
		Status:  runtimepkg.RunSucceeded,
		Outcome: "complete",
		// Every declared output is recorded (ADR-0176 §3): factory-plan's implement step also declares source-code; a
		// workflow that does not declare it refuses the draft without failing the run (AC-M19-4).
		Artifacts: []runtimepkg.Artifact{
			{Type: "unit-result", Format: "json", Content: unitResult(unit, obligation)},
			{Type: "source-code", Format: "git-ref", Content: "refs/heads/main"},
		},
	}
}

// unitsFake is a fake data plane whose runs finish, export a real bundle (so a readiness check has a candidate commit)
// and report a unit-result per run (the per-run Results map lets each Unit's attempt report its own result).
func unitsFake(bundle string, results map[string]runtimepkg.RunResult) *runtimepkg.Fake {
	f := runtimepkg.NewFake()
	f.Done = true
	f.Export = runtimepkg.Export{Path: bundle, Ref: "refs/heads/main"}
	f.Results = results
	return f
}

// unitsWorkflow is a workflow whose `implement` stage implements the plan's Units one at a time (ADR-0114 §2).
func unitsWorkflow(name string) *factoryv1.Workflow {
	wf := workflowOf(name,
		stage("implement", func(s *factoryv1.StageSpec) {
			s.AgentRef = &factoryv1.LocalRef{Name: "developer"}
			s.Outputs = []string{"unit-result"}
		}),
		stage("review", func(s *factoryv1.StageSpec) { s.AgentRef = &factoryv1.LocalRef{Name: "reviewer"} }),
	)
	wf.Spec.UnitExecution = &factoryv1.UnitExecutionSpec{Stage: "implement"}
	return wf
}

// unitStepWorkflow is a workflow whose `implement` stage declares its agent on its single step (not the stage) — the
// shape factory-plan uses (ADR-0114 §2, ADR-0117 §3).
func unitStepWorkflow(name string) *factoryv1.Workflow {
	wf := workflowOf(name,
		stage("implement", func(s *factoryv1.StageSpec) {
			s.Steps = []factoryv1.StageStepSpec{{
				Name:     "write-code",
				AgentRef: &factoryv1.LocalRef{Name: "developer"},
				Inputs:   []string{"spec"},
				Outputs:  []string{"unit-result"},
			}}
		}),
		stage("review", func(s *factoryv1.StageSpec) { s.AgentRef = &factoryv1.LocalRef{Name: "reviewer"} }),
	)
	wf.Spec.UnitExecution = &factoryv1.UnitExecutionSpec{Stage: "implement"}
	return wf
}

// unitsManifestArtifact is the item's approved units-of-work manifest (as the planner stage would have published it).
func unitsManifestArtifact(item, content string) *factoryv1.Artifact {
	return &factoryv1.Artifact{
		ObjectMeta: metav1.ObjectMeta{Name: item + "-units", Namespace: "default"},
		Spec: factoryv1.ArtifactSpec{
			WorkItemRef:     factoryv1.LocalRef{Name: item, Namespace: "default"},
			Stage:           "plan",
			ArtifactTypeRef: factoryv1.LocalRef{Name: "units-of-work", Namespace: "default"},
			Content:         content,
		},
	}
}

// unitsRig wires the item engine, the workspace/run/check controllers and a fake data plane for a Units item.
func unitsRig(t *testing.T, exec *checks.FakeExecutor, bundle string, results map[string]runtimepkg.RunResult) *m4Rig {
	t.Helper()
	rig := newM4Rig(t, exec,
		artifactTypeResource(t, "unit-result"),
		unitsWorkflow("units"),
		itemWithRepos("item-1", "units", "repo-a"),
		unitsManifestArtifact("item-1", unitsManifest),
	)
	rig.ar.ArtifactTypes = artifactResolver(rig.c)
	rig.ar.Provider = unitsFake(bundle, results)
	return rig
}

// runsByUnit maps each attempt run to the Unit it implements.
func runsByUnit(t *testing.T, c client.Client) map[string]factoryv1.AgentRun {
	t.Helper()
	out := map[string]factoryv1.AgentRun{}
	for _, run := range listAgentRuns(t, c) {
		out[run.Spec.Unit] = run
	}
	return out
}

// hasArtifact reports whether the item has an artifact of the given type.
func hasArtifact(t *testing.T, c client.Client, typ string) bool {
	t.Helper()
	for _, a := range listArtifacts(t, c) {
		if a.Spec.ArtifactTypeRef.Name == typ {
			return true
		}
	}
	return false
}

// AC-M15-1: the units-of-work ArtifactType's JSON Schema (the real definition) accepts a conforming manifest and
// rejects a non-conforming one; the pure parser's rules are proven in controlplane/internal/units/units_test.go.
func TestAC_M15_1_UnitManifestSchema(t *testing.T) {
	scheme := testScheme(t)
	c := testClient(t, scheme, artifactTypeResource(t, "units-of-work"))
	typ, err := artifactResolver(c).Resolve(context.Background(), "units-of-work")
	if err != nil {
		t.Fatal(err)
	}
	if typ.Format != "json" || typ.Schema == nil {
		t.Fatalf("units-of-work = %+v, want a json ArtifactType with a JSON Schema", typ)
	}
	if err := typ.Schema.ValidateJSON(unitsManifest); err != nil {
		t.Fatalf("a conforming manifest was rejected: %v", err)
	}
	if err := typ.Schema.ValidateJSON(`{"units":[{"id":"u1","title":"t","obligations":[]}]}`); err == nil {
		t.Fatal("a manifest with no obligations should be rejected by the schema")
	}
}

// AC-M15-2: the engine implements one Unit at a time — each attempt's AgentRun names the Unit it implements, and the
// engine selects the next Unit only when its dependencies are ready (ADR-0114 §2).
func TestAC_M15_2_EngineImplementsOneUnitAtATime(t *testing.T) {
	bundle, _ := m4Bundle(t)
	rig := unitsRig(t, &checks.FakeExecutor{}, bundle, map[string]runtimepkg.RunResult{
		"item-1-implement-u1-r1": unitRunResult("u1", "o1"),
		"item-1-implement-u2-r1": unitRunResult("u2", "o2"),
	})

	// Only the first Unit (u1, whose dependencies are empty) is started first.
	driveM4(t, rig, "item-1", true, func(*factoryv1.WorkItem) bool {
		return len(listAgentRuns(t, rig.c)) >= 1
	})
	runs := runsByUnit(t, rig.c)
	if len(runs) != 1 {
		t.Fatalf("unit runs = %d, want exactly 1 (one Unit at a time)", len(runs))
	}
	if runs["u1"].Spec.Unit != "u1" {
		t.Fatalf("the first attempt = %+v, want it to name u1", runs["u1"].Spec)
	}
	if _, ok := runs["u2"]; ok {
		t.Fatal("u2 must not start before its dependency u1 is ready")
	}
	// The run job carries the Unit id to the data plane, so it knows which Unit it implements.
	if spec, ok := rig.ar.Provider.(*runtimepkg.Fake).Spec("default", "item-1", "item-1-implement-u1-r1"); !ok || spec.Unit != "u1" {
		t.Fatalf("run job = %+v, want it to carry the Unit id", spec)
	}

	// Only once u1 is ready does the engine start u2.
	driveM4(t, rig, "item-1", true, func(*factoryv1.WorkItem) bool {
		return len(listAgentRuns(t, rig.c)) >= 2
	})
	runs = runsByUnit(t, rig.c)
	if len(runs) != 2 {
		t.Fatalf("unit runs = %d, want 2", len(runs))
	}
	if runs["u1"].Spec.Unit != "u1" || runs["u2"].Spec.Unit != "u2" {
		t.Fatalf("runs = %+v, want each attempt to name its Unit", runs)
	}
}

// AC-M15-3: a Unit's attempt publishes a schema-valid unit-result and the Unit's readiness check runs; a failing check
// leaves the Unit not ready (and the stage does not advance), and a non-conforming result is rejected so the run fails
// and nothing is recorded (ADR-0114 §3).
func TestAC_M15_3_UnitResultIsValidatedAndTheReadinessCheckRuns(t *testing.T) {
	bundle, _ := m4Bundle(t)
	results := map[string]runtimepkg.RunResult{
		"item-1-implement-u1-r1": unitRunResult("u1", "o1"),
		"item-1-implement-u2-r1": unitRunResult("u2", "o2"),
	}

	// A conforming unit-result is recorded, and the readiness check for u1 is created and runs.
	pass := unitsRig(t, &checks.FakeExecutor{}, bundle, results)
	driveM4(t, pass, "item-1", true, func(*factoryv1.WorkItem) bool {
		crs := listCheckRuns(t, pass.c)
		return len(crs) >= 1 && crs[0].Status.Phase == factoryv1.CheckRunSucceeded
	})
	if !hasArtifact(t, pass.c, "unit-result") {
		t.Fatal("the conforming unit-result was not recorded")
	}
	crs := listCheckRuns(t, pass.c)
	if len(crs) != 1 || crs[0].Spec.RepositoryRef.Name != "repo-a" || crs[0].Spec.Check != "unit-tests" {
		t.Fatalf("readiness checks = %+v, want one repo-a/unit-tests for u1", crs)
	}
	if crs[0].Status.Result != factoryv1.CheckPass {
		t.Fatalf("readiness check result = %q, want pass", crs[0].Status.Result)
	}

	// A failing readiness check leaves the Unit not ready and the stage does not advance.
	fail := unitsRig(t, &checks.FakeExecutor{Result: &checks.Result{Passed: false, ExitCode: 1, Log: "boom"}}, bundle, results)
	got := driveM4(t, fail, "item-1", true, func(*factoryv1.WorkItem) bool {
		crs := listCheckRuns(t, fail.c)
		return len(crs) >= 1 && crs[0].Status.Phase == factoryv1.CheckRunFailed
	})
	if got.Status.Stage != "implement" {
		t.Fatalf("stage = %q, want implement (a failed readiness check must not advance the item)", got.Status.Stage)
	}
	if runs := listAgentRuns(t, fail.c); len(runs) != 1 {
		t.Fatalf("unit runs = %d, want 1 (u2 must not start while u1 is not ready)", len(runs))
	}

	// A non-conforming unit-result is rejected: the run fails and nothing is recorded.
	bad := unitsRig(t, &checks.FakeExecutor{}, bundle, map[string]runtimepkg.RunResult{
		"item-1-implement-u1-r1": {
			Status:    runtimepkg.RunSucceeded,
			Artifacts: []runtimepkg.Artifact{{Type: "unit-result", Format: "json", Content: `{"unit":"u1"}`}},
		},
	})
	driveM4(t, bad, "item-1", true, func(*factoryv1.WorkItem) bool {
		runs := listAgentRuns(t, bad.c)
		return len(runs) >= 1 && runs[0].Status.Phase == factoryv1.RunFailed
	})
	if runs := listAgentRuns(t, bad.c); len(runs) != 1 || runs[0].Status.Phase != factoryv1.RunFailed {
		t.Fatalf("runs = %+v, want the attempt to fail on a non-conforming unit-result", runs)
	}
	if hasArtifact(t, bad.c, "unit-result") {
		t.Fatal("a non-conforming unit-result must never be recorded")
	}
}

// AC-M15-4: the item leaves the Unit stage only when every Unit is ready (ADR-0114 §4).
func TestAC_M15_4_BarrierAdvancesWhenEveryUnitIsReady(t *testing.T) {
	bundle, _ := m4Bundle(t)
	rig := unitsRig(t, &checks.FakeExecutor{}, bundle, map[string]runtimepkg.RunResult{
		"item-1-implement-u1-r1": unitRunResult("u1", "o1"),
		"item-1-implement-u2-r1": unitRunResult("u2", "o2"),
	})

	// Both attempts exist, but the stage has not advanced: the barrier is not met until every Unit is ready.
	got := driveM4(t, rig, "item-1", true, func(*factoryv1.WorkItem) bool {
		return len(listAgentRuns(t, rig.c)) >= 2
	})
	if got.Status.Stage != "implement" {
		t.Fatalf("stage = %q, want implement while the second Unit is not yet ready", got.Status.Stage)
	}

	// Once every Unit is ready the item advances past the Unit stage.
	got = driveM4(t, rig, "item-1", true, atStage("review"))
	if got.Status.Stage != "review" {
		t.Fatalf("stage = %q, want review (the completeness barrier is met)", got.Status.Stage)
	}
	crs := listCheckRuns(t, rig.c)
	if len(crs) != 2 {
		t.Fatalf("readiness checks = %d, want 2 (one per Unit)", len(crs))
	}
	for _, cr := range crs {
		if cr.Status.Phase != factoryv1.CheckRunSucceeded || cr.Status.Result != factoryv1.CheckPass {
			t.Fatalf("check %s = %+v, want Succeeded/pass", cr.Name, cr.Status)
		}
	}
}

// AC-M15-5: a Unit run's task names the Unit it implements and that Unit's obligations, so the agent publishes a
// unit-result naming exactly this run's Unit — never the first Unit in the delivered manifest — and every Unit becomes
// ready (ADR-0114 §2). Before the fix the task was only "Complete the implement stage … produce source-code,
// unit-result", so the agent read the manifest's first Unit and reported u1 for every run; the engine refused u2
// ("the unit-result names unit \"u1\", not \"u2\"") and the item spun.
func TestAC_M15_5_UnitRunTaskNamesItsOwnUnit(t *testing.T) {
	bundle, _ := m4Bundle(t)
	rig := unitsRig(t, &checks.FakeExecutor{}, bundle, map[string]runtimepkg.RunResult{
		"item-1-implement-u1-r1": unitRunResult("u1", "o1"),
		"item-1-implement-u2-r1": unitRunResult("u2", "o2"),
	})

	// Every Unit becomes ready, so the item leaves the Unit stage (the completeness barrier, ADR-0114 §4).
	got := driveM4(t, rig, "item-1", true, atStage("review"))
	if got.Status.Stage != "review" {
		t.Fatalf("stage = %q, want review (every Unit must become ready): %s", got.Status.Stage, got.Status.Message)
	}

	// Each run's task names its own Unit (and only its own) and that Unit's obligations, so the agent never has to guess.
	fake := rig.ar.Provider.(*runtimepkg.Fake)
	for _, tc := range []struct{ run, unit, other, obligation string }{
		{"item-1-implement-u1-r1", "u1", "u2", "o1"},
		{"item-1-implement-u2-r1", "u2", "u1", "o2"},
	} {
		spec, ok := fake.Spec("default", "item-1", tc.run)
		if !ok {
			t.Fatalf("run %q was not started", tc.run)
		}
		task := spec.Task.User
		if !strings.Contains(task, `"`+tc.unit+`"`) {
			t.Fatalf("unit run %s task = %q, want it to name its own Unit %q", tc.run, task, tc.unit)
		}
		if strings.Contains(task, `"`+tc.other+`"`) {
			t.Fatalf("unit run %s task = %q, want it to name only its own Unit, not %q", tc.run, task, tc.other)
		}
		if !strings.Contains(task, tc.obligation) {
			t.Fatalf("unit run %s task = %q, want it to name its obligation %q", tc.run, task, tc.obligation)
		}
	}

	// Each attempt published a unit-result naming the Unit its run implements, so the ledger is complete.
	units := map[string]bool{}
	for _, a := range listArtifacts(t, rig.c) {
		if a.Spec.ArtifactTypeRef.Name != "unit-result" {
			continue
		}
		var body struct {
			Unit string `json:"unit"`
		}
		if err := json.Unmarshal([]byte(a.Spec.Content), &body); err != nil {
			t.Fatalf("unit-result is not JSON: %v", err)
		}
		units[body.Unit] = true
	}
	if !units["u1"] || !units["u2"] {
		t.Fatalf("unit-results = %v, want u1 and u2", units)
	}
}

// AC-M15-6: a Unit run that changes nothing (no export) still has a readiness check, and that check runs against the
// run's base commit — its resolved candidate, or the pinned base (ADR-0128's status.baseCommit) — never the empty
// export. So the Unit becomes ready and the item advances, instead of spinning: before the fix the check's commit was
// the empty export, it could not run against any commit, and a correct no-op re-implement never became ready
// (ADR-0114 §3, ADR-0122 §2).
func TestAC_M15_6_NoChangeRunReadinessCheckUsesTheRunBase(t *testing.T) {
	// Every run reports its unit-result but exports nothing: the code was already in the candidate, so the attempt is
	// a no-op (ADR-0122 §2). The item's candidate stays empty, so each run's base is the pinned workspace commit.
	f := runtimepkg.NewFake()
	f.Done = true
	f.Export = runtimepkg.Export{} // no run exports a bundle
	f.Results = map[string]runtimepkg.RunResult{
		"item-1-implement-u1-r1": unitRunResult("u1", "o1"),
		"item-1-implement-u2-r1": unitRunResult("u2", "o2"),
	}
	rig := newM4Rig(t, &checks.FakeExecutor{RequireCommit: true},
		artifactTypeResource(t, "unit-result"),
		unitsWorkflow("units"),
		itemWithRepos("item-1", "units", "repo-a"),
		unitsManifestArtifact("item-1", unitsManifest),
	)
	rig.ar.ArtifactTypes = artifactResolver(rig.c)
	rig.ar.Provider = f

	// Both Units become ready, so the item leaves the Unit stage (the completeness barrier, ADR-0114 §4) — it does not
	// spin on a readiness check that has no commit to run against.
	got := driveM4(t, rig, "item-1", true, atStage("review"))
	if got.Status.Stage != "review" {
		t.Fatalf("stage = %q, want review (a no-op run's readiness check must pass): %s", got.Status.Stage, got.Status.Message)
	}

	// Each Unit's readiness check ran against the run's base commit (the pinned base, since the item has no candidate),
	// never the empty export.
	crs := listCheckRuns(t, rig.c)
	if len(crs) != 2 {
		t.Fatalf("readiness checks = %d, want 2 (one per Unit)", len(crs))
	}
	for _, cr := range crs {
		if cr.Spec.Commit == "" {
			t.Fatalf("readiness check %s commit is empty, want the run's base commit", cr.Name)
		}
		if cr.Spec.Commit != "aaaa" {
			t.Fatalf("readiness check %s commit = %q, want the run's base commit %q", cr.Name, cr.Spec.Commit, "aaaa")
		}
		if cr.Status.Phase != factoryv1.CheckRunSucceeded || cr.Status.Result != factoryv1.CheckPass {
			t.Fatalf("readiness check %s = %+v, want Succeeded/pass", cr.Name, cr.Status)
		}
	}
}

// unitStepRig wires a Units item whose `implement` stage declares its agent on its single step, with that agent
// resolvable (so the run job carries it) and the step's declared input artifact present.
func unitStepRig(t *testing.T, bundle string, results map[string]runtimepkg.RunResult) *m4Rig {
	t.Helper()
	rig := newM4Rig(t, &checks.FakeExecutor{},
		artifactTypeResource(t, "unit-result"),
		unitStepWorkflow("units"),
		itemWithRepos("item-1", "units", "repo-a"),
		unitsManifestArtifact("item-1", unitsManifest),
		stepAgent("developer", "developer system prompt", "coding"),
		&factoryv1.Artifact{
			ObjectMeta: metav1.ObjectMeta{Name: "item-1-spec", Namespace: "default"},
			Spec: factoryv1.ArtifactSpec{
				WorkItemRef:     factoryv1.LocalRef{Name: "item-1"},
				Stage:           "plan",
				ArtifactTypeRef: factoryv1.LocalRef{Name: "spec"},
				Content:         "the approved specification body",
			},
		},
	)
	rig.ar.ArtifactTypes = artifactResolver(rig.c)
	rig.ar.Agents = &agent.K8sResolver{Client: rig.c, Namespace: "default"}
	rig.ar.Provider = unitsFake(bundle, results)
	return rig
}

// AC-M17-5: a Unit stage that declares its agent on its step (not the stage) resolves that agent, so each Unit run
// carries it — spec.agentRef and the delivered agent job are the step's agent — and the item advances past the Unit
// stage. A Unit stage whose agent cannot be resolved is rejected at compile time (compiler_test.go).
func TestAC_M17_5_UnitStageResolvesAgentFromItsStep(t *testing.T) {
	bundle, _ := m4Bundle(t)
	rig := unitStepRig(t, bundle, map[string]runtimepkg.RunResult{
		"item-1-implement-u1-r1": unitRunResult("u1", "o1"),
		"item-1-implement-u2-r1": unitRunResult("u2", "o2"),
	})

	// The first Unit's run carries the step's agent — never the empty agentRef that made the data plane fail with
	// "no agent was delivered for this run".
	driveM4(t, rig, "item-1", true, func(*factoryv1.WorkItem) bool {
		return len(listAgentRuns(t, rig.c)) >= 1
	})
	run := runsByUnit(t, rig.c)["u1"]
	if run.Spec.AgentRef.Name != "developer" {
		t.Fatalf("unit run agentRef = %q, want developer (the step's agent)", run.Spec.AgentRef.Name)
	}
	// The delivered run job carries the resolved agent, so the data plane gets an agent.json.
	spec, ok := rig.ar.Provider.(*runtimepkg.Fake).Spec("default", "item-1", "item-1-implement-u1-r1")
	if !ok {
		t.Fatal("the u1 run was not started")
	}
	if spec.Agent.ID != "developer" || spec.Agent.System != "developer system prompt" {
		t.Fatalf("run job agent = %+v, want the step's developer agent", spec.Agent)
	}
	// The step's declared input reaches the Unit run, so the agent gets its context.
	if !inputDelivered(spec, "spec") {
		t.Fatalf("unit run inputs = %+v, want the step's spec input", spec.Inputs)
	}

	// Every Unit becomes ready, so the item leaves the Unit stage.
	got := driveM4(t, rig, "item-1", true, atStage("review"))
	if got.Status.Stage != "review" {
		t.Fatalf("stage = %q, want review (the Unit stage advanced)", got.Status.Stage)
	}
}

// AC-M19-6: the Unit run is told the item's repositories (the Repository CR names) so the agent can name the right one
// in a readiness-check identity; the engine validates a manifest's check identities against those repositories before
// implementing it — a manifest naming a repository the item does not have (or a check it does not declare) fails the
// item early with a clear error naming the allowed names, instead of a Unit failing later when its readiness CheckRun
// cannot resolve — and a manifest naming the real Repository CR name passes and the Unit becomes ready (ADR-0114 §3).
func TestAC_M19_6_UnitCheckIdentityIsValidatedAgainstTheItemsRepositories(t *testing.T) {
	bundle, _ := m4Bundle(t)
	results := map[string]runtimepkg.RunResult{
		"item-1-implement-u1-r1": unitRunResult("u1", "o1"),
		"item-1-implement-u2-r1": unitRunResult("u2", "o2"),
	}

	// A manifest whose readiness check names a repository the item does not have is rejected early: the item fails
	// naming the unknown repository and the allowed one, and no Unit run or readiness check is ever created.
	unknownRepo := `{"units":[{"id":"u1","title":"First slice","dependsOn":[],"criteria":["AC-1"],` +
		`"obligations":[{"id":"o1","description":"it works","checks":["factory-demo-service/test"]}]}]}`
	rig := newM4Rig(t, &checks.FakeExecutor{},
		artifactTypeResource(t, "unit-result"),
		unitsWorkflow("units"),
		itemWithRepos("item-1", "units", "repo-a"),
		unitsManifestArtifact("item-1", unknownRepo),
	)
	rig.ar.ArtifactTypes = artifactResolver(rig.c)
	rig.ar.Provider = unitsFake(bundle, results)
	got := driveM4(t, rig, "item-1", true, reached(factoryv1.WorkItemPhase("Failed")))
	if got.Status.Phase != factoryv1.WorkItemPhase("Failed") {
		t.Fatalf("phase = %q, want Failed (the manifest must be rejected)", got.Status.Phase)
	}
	if !strings.Contains(got.Status.Message, "factory-demo-service") || !strings.Contains(got.Status.Message, "repo-a") {
		t.Fatalf("message = %q, want it to name the unknown repository and the allowed one", got.Status.Message)
	}
	if runs := listAgentRuns(t, rig.c); len(runs) != 0 {
		t.Fatalf("unit runs = %d, want 0 (the manifest was rejected before implementing)", len(runs))
	}
	if crs := listCheckRuns(t, rig.c); len(crs) != 0 {
		t.Fatalf("readiness checks = %d, want 0", len(crs))
	}

	// A check the repository does not declare is rejected too (the repository is known, the check is not).
	unknownCheck := `{"units":[{"id":"u1","title":"First slice","dependsOn":[],"criteria":["AC-1"],` +
		`"obligations":[{"id":"o1","description":"it works","checks":["repo-a/ghost-check"]}]}]}`
	badCheck := newM4Rig(t, &checks.FakeExecutor{},
		artifactTypeResource(t, "unit-result"),
		unitsWorkflow("units"),
		itemWithRepos("item-1", "units", "repo-a"),
		unitsManifestArtifact("item-1", unknownCheck),
	)
	badCheck.ar.ArtifactTypes = artifactResolver(badCheck.c)
	badCheck.ar.Provider = unitsFake(bundle, results)
	gotCheck := driveM4(t, badCheck, "item-1", true, reached(factoryv1.WorkItemPhase("Failed")))
	if gotCheck.Status.Phase != factoryv1.WorkItemPhase("Failed") || !strings.Contains(gotCheck.Status.Message, "ghost-check") {
		t.Fatalf("phase/message = %q/%q, want Failed naming the undeclared check", gotCheck.Status.Phase, gotCheck.Status.Message)
	}

	// A manifest naming the item's real Repository CR name passes: the Unit run is told the item's repositories, and the
	// Unit becomes ready so the item leaves the Unit stage.
	good := unitsRig(t, &checks.FakeExecutor{}, bundle, results)
	got = driveM4(t, good, "item-1", true, atStage("review"))
	if got.Status.Stage != "review" {
		t.Fatalf("stage = %q, want review (the Unit became ready)", got.Status.Stage)
	}
	spec, ok := good.ar.Provider.(*runtimepkg.Fake).Spec("default", "item-1", "item-1-implement-u1-r1")
	if !ok {
		t.Fatal("the u1 run was not started")
	}
	if len(spec.Repositories) != 1 || spec.Repositories[0] != "repo-a" {
		t.Fatalf("run job repositories = %v, want [repo-a] (the agent must know the resource name)", spec.Repositories)
	}
}
