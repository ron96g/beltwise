// Acceptance tests for CheckRuns and the check gate.
// Registry: acceptance/criteria.yaml (ADR-0100, ADR-0103).
package acceptance

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/checks"
	"github.com/ron96g/beltwise/controlplane/internal/controller"
	"github.com/ron96g/beltwise/controlplane/internal/ingest"
	"github.com/ron96g/beltwise/controlplane/internal/repository"
	runtimepkg "github.com/ron96g/beltwise/controlplane/internal/runtime"
	"github.com/ron96g/beltwise/controlplane/internal/workspace"
)

func listCheckRuns(t *testing.T, c client.Client) []factoryv1.CheckRun {
	t.Helper()
	var list factoryv1.CheckRunList
	if err := c.List(context.Background(), &list, client.InNamespace("default")); err != nil {
		t.Fatal(err)
	}
	return list.Items
}

func getCheckRun(t *testing.T, c client.Client, name string) *factoryv1.CheckRun {
	t.Helper()
	var got factoryv1.CheckRun
	if err := c.Get(context.Background(), types.NamespacedName{Name: name, Namespace: "default"}, &got); err != nil {
		t.Fatal(err)
	}
	return &got
}

// fakeWithExport is a fake data plane whose run succeeds and exports a real bundle, so the AgentRun controller ingests
// a candidate commit.
func fakeWithExport(bundle string) *runtimepkg.Fake {
	f := runtimepkg.NewFake()
	f.Done = true
	f.Result = runtimepkg.RunResult{Status: runtimepkg.RunSucceeded, Outcome: "pass"}
	f.Export = runtimepkg.Export{Path: bundle, Ref: "refs/heads/main"}
	return f
}

// m4Bundle creates a source repository and a git bundle of its main branch, returning the bundle path and head commit.
func m4Bundle(t *testing.T) (bundle, head string) {
	t.Helper()
	src, head := sourceRepo(t)
	bundle = filepath.Join(t.TempDir(), "export.bundle")
	gitRun(t, src, "bundle", "create", "-q", bundle, "refs/heads/main")
	return bundle, head
}

// m4Rig wires the item engine, the workspace controller, the run controller and the check controller over one fake
// client, so a check gate can be driven end to end.
type m4Rig struct {
	wi   *controller.WorkItemReconciler
	ws   *controller.WorkspaceReconciler
	ar   *controller.AgentRunReconciler
	cr   *controller.CheckRunReconciler
	exec *checks.FakeExecutor
	c    client.Client
}

func newM4Rig(t *testing.T, exec *checks.FakeExecutor, objs ...client.Object) *m4Rig {
	t.Helper()
	scheme := testScheme(t)
	c := testClient(t, scheme, objs...)
	repos := map[string]repository.Repository{
		"repo-a": {Name: "repo-a", DefaultBranch: "aaaa", Checks: map[string]repository.Check{
			"unit-tests": {Command: "make test"},
		}},
	}
	// The factory-owned mirror store both the run's Ingestor and the Mirror a later run locates its candidate seed
	// through (ADR-0127): one root, so an ingested candidate is locatable.
	mirrors := &ingest.GitBundleIngest{Root: t.TempDir()}
	return &m4Rig{
		wi: &controller.WorkItemReconciler{
			Client:       c,
			Scheme:       scheme,
			Repositories: &repository.MemoryResolver{Repos: repos},
		},
		ws: &controller.WorkspaceReconciler{
			Client:   c,
			Scheme:   scheme,
			Resolver: &repository.MemoryResolver{Repos: repos},
			Preparer: &workspace.FakePreparer{Root: t.TempDir()},
		},
		ar: &controller.AgentRunReconciler{
			Client:   c,
			Scheme:   scheme,
			Provider: doneFake(),
			Ingestor: mirrors,
			Mirror:   mirrors,
		},
		cr: &controller.CheckRunReconciler{
			Client:   c,
			Scheme:   scheme,
			Resolver: &repository.MemoryResolver{Repos: repos},
			Executor: exec,
		},
		exec: exec,
		c:    c,
	}
}

// driveM4 reconciles the item, its workspaces and its runs — and, when withChecks, its check runs — until stop holds.
func driveM4(t *testing.T, rig *m4Rig, name string, withChecks bool, stop func(*factoryv1.WorkItem) bool) *factoryv1.WorkItem {
	t.Helper()
	key := types.NamespacedName{Name: name, Namespace: "default"}
	for i := 0; i < 80; i++ {
		if _, err := rig.wi.Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
			t.Fatalf("workitem reconcile: %v", err)
		}
		for _, ws := range listWorkspaces(t, rig.c) {
			wn := types.NamespacedName{Name: ws.Name, Namespace: "default"}
			if _, err := rig.ws.Reconcile(context.Background(), ctrl.Request{NamespacedName: wn}); err != nil {
				t.Fatalf("workspace reconcile: %v", err)
			}
		}
		for _, run := range listAgentRuns(t, rig.c) {
			rn := types.NamespacedName{Name: run.Name, Namespace: "default"}
			if _, err := rig.ar.Reconcile(context.Background(), ctrl.Request{NamespacedName: rn}); err != nil {
				t.Fatalf("agentrun reconcile: %v", err)
			}
		}
		if withChecks {
			for _, cr := range listCheckRuns(t, rig.c) {
				cn := types.NamespacedName{Name: cr.Name, Namespace: "default"}
				if _, err := rig.cr.Reconcile(context.Background(), ctrl.Request{NamespacedName: cn}); err != nil {
					t.Fatalf("checkrun reconcile: %v", err)
				}
			}
		}
		if got := getItem(t, rig.c, name); stop(got) {
			return got
		}
	}
	t.Fatalf("the item did not converge")
	return nil
}

// AC-M4-1: a workflow stage with a check gate creates a CheckRun for the item's candidate commit and the item waits
// until it finishes; re-reconciling creates no duplicate.
func TestAC_M4_1_CheckGateCreatesOneCheckRun(t *testing.T) {
	workflow := workflowOf("m4-check",
		stage("implement", func(s *factoryv1.StageSpec) { s.AgentRef = &factoryv1.LocalRef{Name: "developer"} }),
		stage("verify", func(s *factoryv1.StageSpec) {
			s.Gate = &factoryv1.GateSpec{Type: "check", Check: "unit-tests"}
		}),
	)
	bundle, head := m4Bundle(t)
	rig := newM4Rig(t, &checks.FakeExecutor{}, workflow, itemWithRepos("item-1", "m4-check", "repo-a"))
	rig.ar.Provider = fakeWithExport(bundle)

	got := driveM4(t, rig, "item-1", false, func(*factoryv1.WorkItem) bool {
		return len(listCheckRuns(t, rig.c)) >= 1
	})

	if got.Status.Phase != factoryv1.WorkItemPhase("Running") || got.Status.Message != "waiting for the check" {
		t.Fatalf("item phase/message = %q/%q, want Running/waiting for the check", got.Status.Phase, got.Status.Message)
	}
	runs := listCheckRuns(t, rig.c)
	if len(runs) != 1 {
		t.Fatalf("check runs = %d, want 1", len(runs))
	}
	if runs[0].Spec.Commit != head {
		t.Fatalf("check run commit = %q, want the candidate commit %q", runs[0].Spec.Commit, head)
	}
	if runs[0].Spec.Check != "unit-tests" || runs[0].Spec.RepositoryRef.Name != "repo-a" {
		t.Fatalf("check run spec = %+v, want unit-tests on repo-a", runs[0].Spec)
	}

	// Idempotent: re-reconciling the item at the same stage creates no duplicate CheckRun.
	key := types.NamespacedName{Name: "item-1", Namespace: "default"}
	for i := 0; i < 5; i++ {
		if _, err := rig.wi.Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
			t.Fatal(err)
		}
	}
	if runs := listCheckRuns(t, rig.c); len(runs) != 1 {
		t.Fatalf("check runs = %d after re-reconciling, want exactly 1", len(runs))
	}
}

// AC-M4-2: the CheckRun controller resolves the check's command from the Repository definition and executes it against
// the exported commit, recording pass/fail with the captured output as evidence.
func TestAC_M4_2_CheckRunResolvesAndRecordsEvidence(t *testing.T) {
	scheme := testScheme(t)
	resolver := &repository.MemoryResolver{Repos: map[string]repository.Repository{
		"repo-a": {Name: "repo-a", Checks: map[string]repository.Check{"unit-tests": {Command: "make test"}}},
	}}

	newRun := func(name string) *factoryv1.CheckRun {
		return &factoryv1.CheckRun{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"},
			Spec: factoryv1.CheckRunSpec{
				WorkItemRef:   factoryv1.LocalRef{Name: "item-1"},
				RepositoryRef: factoryv1.LocalRef{Name: "repo-a"},
				Check:         "unit-tests",
				Commit:        "c0ffee",
			},
		}
	}

	// Passing command.
	exec := &checks.FakeExecutor{Result: &checks.Result{Passed: true, ExitCode: 0, Log: "all green"}}
	c := testClient(t, scheme, newRun("item-1-verify-r1"))
	r := &controller.CheckRunReconciler{Client: c, Scheme: scheme, Resolver: resolver, Executor: exec}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "item-1-verify-r1", Namespace: "default"}}); err != nil {
		t.Fatal(err)
	}
	reqs := exec.Requests()
	if len(reqs) != 1 || reqs[0].Command != "make test" || reqs[0].Commit != "c0ffee" {
		t.Fatalf("executor requests = %+v, want the resolved command against the candidate commit", reqs)
	}
	got := getCheckRun(t, c, "item-1-verify-r1")
	if got.Status.Phase != factoryv1.CheckRunSucceeded || got.Status.Result != factoryv1.CheckPass {
		t.Fatalf("status = %+v, want Succeeded/pass", got.Status)
	}
	if got.Status.Evidence == nil || got.Status.Evidence.Result != factoryv1.CheckPass ||
		got.Status.Evidence.ExitCode != 0 || got.Status.Evidence.Log != "all green" {
		t.Fatalf("evidence = %+v, want pass/0/all green", got.Status.Evidence)
	}

	// Failing command.
	execFail := &checks.FakeExecutor{Result: &checks.Result{Passed: false, ExitCode: 2, Log: "boom"}}
	cFail := testClient(t, scheme, newRun("item-1-verify-r1-fail"))
	rFail := &controller.CheckRunReconciler{Client: cFail, Scheme: scheme, Resolver: resolver, Executor: execFail}
	if _, err := rFail.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "item-1-verify-r1-fail", Namespace: "default"}}); err != nil {
		t.Fatal(err)
	}
	gotFail := getCheckRun(t, cFail, "item-1-verify-r1-fail")
	if gotFail.Status.Phase != factoryv1.CheckRunFailed || gotFail.Status.Result != factoryv1.CheckFail {
		t.Fatalf("status = %+v, want Failed/fail", gotFail.Status)
	}
	if gotFail.Status.Evidence == nil || gotFail.Status.Evidence.ExitCode != 2 || gotFail.Status.Evidence.Log != "boom" {
		t.Fatalf("evidence = %+v, want fail/2/boom", gotFail.Status.Evidence)
	}
}

// AC-M4-3: the check gate routes the item by the check's result — pass advances, fail follows the gate's fail route or
// fails the item — and the item's status shows the check evidence.
func TestAC_M4_3_GateRoutesOnTheCheckResult(t *testing.T) {
	bundle, _ := m4Bundle(t)

	// Pass advances to the next declared stage.
	wfPass := workflowOf("m4-pass",
		stage("implement", func(s *factoryv1.StageSpec) { s.AgentRef = &factoryv1.LocalRef{Name: "developer"} }),
		stage("verify", func(s *factoryv1.StageSpec) {
			s.Gate = &factoryv1.GateSpec{Type: "check", Check: "unit-tests"}
		}),
		stage("ship"),
	)
	passRig := newM4Rig(t, &checks.FakeExecutor{Result: &checks.Result{Passed: true, ExitCode: 0, Log: "ok"}},
		wfPass, itemWithRepos("item-1", "m4-pass", "repo-a"))
	passRig.ar.Provider = fakeWithExport(bundle)

	got := driveM4(t, passRig, "item-1", true, atStage("ship"))
	if got.Status.Stage != "ship" {
		t.Fatalf("pass: stage = %q, want ship", got.Status.Stage)
	}
	if got.Status.LastCheck == nil || got.Status.LastCheck.Name != "unit-tests" || got.Status.LastCheck.Result != factoryv1.CheckPass {
		t.Fatalf("pass: lastCheck = %+v, want unit-tests/pass", got.Status.LastCheck)
	}
	checkRuns := listCheckRuns(t, passRig.c)
	if len(checkRuns) != 1 || got.Status.LastCheck.EvidenceRef != checkRuns[0].Name {
		t.Fatalf("pass: lastCheck evidenceRef = %q, check runs = %v", got.Status.LastCheck.EvidenceRef, checkRuns)
	}

	// Fail follows the gate's fail route when present.
	wfFailRoute := workflowOf("m4-fail-route",
		stage("implement", func(s *factoryv1.StageSpec) { s.AgentRef = &factoryv1.LocalRef{Name: "developer"} }),
		stage("verify", func(s *factoryv1.StageSpec) {
			s.Gate = &factoryv1.GateSpec{Type: "check", Check: "unit-tests", Routes: map[string]factoryv1.GateRoute{
				"fail": {Next: "fix"},
			}}
		}),
		stage("ship"),
		stage("fix"),
	)
	failRig := newM4Rig(t, &checks.FakeExecutor{Result: &checks.Result{Passed: false, ExitCode: 1, Log: "boom"}},
		wfFailRoute, itemWithRepos("item-1", "m4-fail-route", "repo-a"))
	failRig.ar.Provider = fakeWithExport(bundle)

	gotFail := driveM4(t, failRig, "item-1", true, atStage("fix"))
	if gotFail.Status.Stage != "fix" {
		t.Fatalf("fail with a route: stage = %q, want fix", gotFail.Status.Stage)
	}
	if gotFail.Status.LastCheck == nil || gotFail.Status.LastCheck.Result != factoryv1.CheckFail {
		t.Fatalf("fail with a route: lastCheck = %+v, want fail", gotFail.Status.LastCheck)
	}

	// Fail without a route fails the item (never silently Done).
	wfFailNoRoute := workflowOf("m4-fail-noroute",
		stage("implement", func(s *factoryv1.StageSpec) { s.AgentRef = &factoryv1.LocalRef{Name: "developer"} }),
		stage("verify", func(s *factoryv1.StageSpec) {
			s.Gate = &factoryv1.GateSpec{Type: "check", Check: "unit-tests"}
		}),
		stage("ship"),
	)
	noRouteRig := newM4Rig(t, &checks.FakeExecutor{Result: &checks.Result{Passed: false, ExitCode: 1, Log: "boom"}},
		wfFailNoRoute, itemWithRepos("item-1", "m4-fail-noroute", "repo-a"))
	noRouteRig.ar.Provider = fakeWithExport(bundle)

	gotNoRoute := driveM4(t, noRouteRig, "item-1", true, reached(factoryv1.WorkItemPhase("Failed")))
	if gotNoRoute.Status.Phase != factoryv1.WorkItemPhase("Failed") {
		t.Fatalf("fail without a route: phase = %q, want Failed", gotNoRoute.Status.Phase)
	}

	// A declared fail route that ends still fails the item: a failed check never reads as Done.
	wfFailEnd := workflowOf("m4-fail-end",
		stage("implement", func(s *factoryv1.StageSpec) { s.AgentRef = &factoryv1.LocalRef{Name: "developer"} }),
		stage("verify", func(s *factoryv1.StageSpec) {
			s.Gate = &factoryv1.GateSpec{Type: "check", Check: "unit-tests", Routes: map[string]factoryv1.GateRoute{
				"fail": {End: true},
			}}
		}),
		stage("ship"),
	)
	endRig := newM4Rig(t, &checks.FakeExecutor{Result: &checks.Result{Passed: false, ExitCode: 1, Log: "boom"}},
		wfFailEnd, itemWithRepos("item-1", "m4-fail-end", "repo-a"))
	endRig.ar.Provider = fakeWithExport(bundle)

	gotEnd := driveM4(t, endRig, "item-1", true, reached(factoryv1.WorkItemPhase("Failed")))
	if gotEnd.Status.Phase != factoryv1.WorkItemPhase("Failed") {
		t.Fatalf("fail with an ending route: phase = %q, want Failed (never Done)", gotEnd.Status.Phase)
	}
	if gotEnd.Status.Message != "check unit-tests failed" {
		t.Fatalf("fail with an ending route: message = %q, want it to name the failed check", gotEnd.Status.Message)
	}
}

// AC-M4-4: a check runs from the factory-owned mirror at the candidate commit (never the agent workspace) inside a
// sandbox with no network, and the item advances only on the executed result.
func TestAC_M4_4_CheckRunsFromTheMirrorAtTheCommit(t *testing.T) {
	requireBwrap(t)
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not available; skipping the bwrap check test")
	}

	const marker = "PINNED-M4-MARKER"
	src := t.TempDir()
	gitRun(t, src, "init", "-q", "-b", "main", ".")
	if err := os.WriteFile(filepath.Join(src, "README.md"), []byte(marker+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, src, "add", "-A")
	gitRun(t, src, "-c", "user.email=t@example.com", "-c", "user.name=t", "commit", "-q", "-m", "init")
	head := trim(gitRun(t, src, "rev-parse", "HEAD"))

	// Ingest the commit into a factory-owned bare mirror (nothing is checked out).
	root := t.TempDir()
	bundle := filepath.Join(t.TempDir(), "export.bundle")
	gitRun(t, src, "bundle", "create", "-q", bundle, "refs/heads/main")
	commit, err := (&ingest.GitBundleIngest{Root: root}).Ingest(context.Background(), "run-1", runtimepkg.Export{Path: bundle, Ref: "refs/heads/main"})
	if err != nil {
		t.Fatalf("ingest: %v", err)
	}
	if commit != head {
		t.Fatalf("ingested commit = %q, want %q", commit, head)
	}

	executor := &checks.BwrapExecutor{Root: root}
	res, err := executor.Execute(context.Background(), checks.Request{
		Commit:  commit,
		Command: "grep -q " + marker + " README.md && echo verified",
	})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if !res.Passed || res.ExitCode != 0 {
		t.Fatalf("result = %+v, want pass with exit 0", res)
	}
	if !strings.Contains(res.Log, "verified") {
		t.Fatalf("log = %q, want the marker output (the check ran from the pinned commit)", res.Log)
	}

	// A failing command is a failure with its exit code.
	fail, err := executor.Execute(context.Background(), checks.Request{Commit: commit, Command: "exit 7"})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if fail.Passed || fail.ExitCode != 7 {
		t.Fatalf("result = %+v, want a failure with exit 7", fail)
	}

	// A check writes into its throwaway checkout, never into the candidate commit (ADR-0080 §6, ADR-0151): the next
	// check's checkout is the commit as it was.
	if w, err := executor.Execute(context.Background(), checks.Request{Commit: commit, Command: "echo changed > README.md && touch out.bin"}); err != nil || !w.Passed {
		t.Fatalf("a build output could not be written: %+v %v", w, err)
	}
	clean, err := executor.Execute(context.Background(), checks.Request{Commit: commit, Command: "! grep -q changed README.md && test ! -e out.bin"})
	if err != nil || !clean.Passed {
		t.Fatalf("a check's writes reached the candidate commit: %+v %v", clean, err)
	}
}

// m4Mirror ingests a small source repository into a factory-owned bare mirror, returning the mirror root and the commit
// it holds (the factory-materialized candidate a check runs against).
func m4Mirror(t *testing.T) (root, commit string) {
	t.Helper()
	bundle, head := m4Bundle(t)
	root = t.TempDir()
	got, err := (&ingest.GitBundleIngest{Root: root}).Ingest(context.Background(), "run-1", runtimepkg.Export{Path: bundle, Ref: "refs/heads/main"})
	if err != nil {
		t.Fatalf("ingest: %v", err)
	}
	if got != head {
		t.Fatalf("ingested commit = %q, want %q", got, head)
	}
	return root, got
}

// AC-M4-5: a check runs with the repository's toolchain. The check sandbox puts the node binary's directory on PATH and
// applies the repository's resolved SandboxProfile's plain env (ADR-0126), so a check whose command is the repository's
// language runtime (node) passes — before the fix the sandbox had only /usr/bin:/bin, so node was not found (exit 127) —
// while the candidate stays read-only and no secret is present (rules 16/18).
func TestAC_M4_5_CheckSandboxFindsTheRepositoryToolchain(t *testing.T) {
	requireBwrap(t)
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not available; skipping the check-sandbox toolchain test")
	}
	node, err = filepath.Abs(node)
	if err != nil {
		t.Fatal(err)
	}
	root, commit := m4Mirror(t)

	executor := &checks.BwrapExecutor{
		Root:  root,
		Node:  node,
		Binds: []string{filepath.Dir(node), filepath.Dir(filepath.Dir(node))},
	}

	// The repository's language runtime is found: `node --version` runs. With only /usr/bin:/bin this is exit 127.
	res, err := executor.Execute(context.Background(), checks.Request{Commit: commit, Command: "node --version"})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if !res.Passed || res.ExitCode != 0 {
		t.Fatalf("result = %+v, want `node --version` to pass (it was exit 127 before the toolchain was bound)", res)
	}
	if !strings.Contains(res.Log, "v") {
		t.Fatalf("log = %q, want node's version output", res.Log)
	}

	// The resolved SandboxProfile's plain env is present in the check sandbox (ADR-0116 §3, ADR-0126).
	envRes, err := executor.Execute(context.Background(), checks.Request{
		Commit:  commit,
		Command: `printf '%s' "$GOTOOLCHAIN"`,
		Env:     map[string]string{"GOTOOLCHAIN": "go1.26.11"},
	})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if !envRes.Passed || strings.TrimSpace(checkOutput(envRes.Log)) != "go1.26.11" {
		t.Fatalf("result = %+v, want the profile env in the sandbox", envRes)
	}

	// No secret is present in the check sandbox (rule 16).
	secret, err := executor.Execute(context.Background(), checks.Request{
		Commit:  commit,
		Command: `printf '%s' "$FACTORY_TOKEN$OPENAI_API_KEY$GITHUB_TOKEN"`,
	})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if strings.TrimSpace(checkOutput(secret.Log)) != "" {
		t.Fatalf("a secret is present in the check sandbox: %q", secret.Log)
	}
}

// checkOutput is a check's log without the sandbox header lines (ADR-0151, ADR-0198's isolation line).
func checkOutput(log string) string {
	for strings.HasPrefix(log, "=== sandbox") {
		_, rest, ok := strings.Cut(log, "\n")
		if !ok {
			return ""
		}
		log = rest
	}
	return log
}
