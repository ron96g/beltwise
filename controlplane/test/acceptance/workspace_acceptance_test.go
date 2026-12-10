// Acceptance tests for the Workspace lifecycle and the read-only code tools.
// Registry: acceptance/criteria.yaml (ADR-0100, ADR-0102).
package acceptance

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/backend"
	"github.com/ron96g/beltwise/controlplane/internal/controller"
	"github.com/ron96g/beltwise/controlplane/internal/repository"
	runtimepkg "github.com/ron96g/beltwise/controlplane/internal/runtime"
	"github.com/ron96g/beltwise/controlplane/internal/tokens"
	"github.com/ron96g/beltwise/controlplane/internal/tools"
	"github.com/ron96g/beltwise/controlplane/internal/workspace"
)

func listWorkspaces(t *testing.T, c client.Client) []factoryv1.Workspace {
	t.Helper()
	var list factoryv1.WorkspaceList
	if err := c.List(context.Background(), &list, client.InNamespace("default")); err != nil {
		t.Fatal(err)
	}
	return list.Items
}

func ownedBy(ws *factoryv1.Workspace, item string) bool {
	for _, ref := range ws.OwnerReferences {
		if ref.Kind == "WorkItem" && ref.Name == item {
			return true
		}
	}
	return false
}

func allReady(workspaces []factoryv1.Workspace) bool {
	for _, ws := range workspaces {
		if ws.Status.Phase != factoryv1.WorkspaceReady {
			return false
		}
	}
	return len(workspaces) > 0
}

// m3Rig wires the three reconcilers over one fake client: the item engine, the workspace controller and the run
// controller.
type m3Rig struct {
	wi *controller.WorkItemReconciler
	ws *controller.WorkspaceReconciler
	ar *controller.AgentRunReconciler
	c  client.Client
}

func newM3Rig(t *testing.T, objs ...client.Object) *m3Rig {
	t.Helper()
	scheme := testScheme(t)
	c := testClient(t, scheme, objs...)
	return &m3Rig{
		wi: &controller.WorkItemReconciler{Client: c, Scheme: scheme},
		ws: &controller.WorkspaceReconciler{
			Client: c, Scheme: scheme,
			Resolver: &repository.MemoryResolver{Repos: map[string]repository.Repository{
				"repo-a": {Name: "repo-a", DefaultBranch: "aaaa"},
				"repo-b": {Name: "repo-b", DefaultBranch: "bbbb"},
			}},
			Preparer: &workspace.FakePreparer{Root: t.TempDir()},
		},
		ar: &controller.AgentRunReconciler{Client: c, Scheme: scheme, Provider: runtimepkg.NewFake()},
		c:  c,
	}
}

// driveM3 reconciles the item, its workspaces and its runs until stop holds.
func driveM3(t *testing.T, rig *m3Rig, name string, stop func(*factoryv1.WorkItem) bool) *factoryv1.WorkItem {
	t.Helper()
	key := types.NamespacedName{Name: name, Namespace: "default"}
	for i := 0; i < 60; i++ {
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
		if got := getItem(t, rig.c, name); stop(got) {
			return got
		}
	}
	t.Fatalf("the item did not converge")
	return nil
}

func itemWithRepos(name, workflow string, repos ...string) *factoryv1.WorkItem {
	item := itemOf(name, workflow)
	for _, repo := range repos {
		item.Spec.RepositoryRefs = append(item.Spec.RepositoryRefs, factoryv1.LocalRef{Name: repo})
	}
	return item
}

// AC-M3-1: an item with repositoryRefs gets one Workspace per repository, owned by the item, and each Workspace reaches
// Ready with a pinned baseCommit and a materialized path.
func TestAC_M3_1_OneWorkspacePerRepository(t *testing.T) {
	workflow := workflowOf("wf", stage("implement", func(s *factoryv1.StageSpec) {
		s.AgentRef = &factoryv1.LocalRef{Name: "developer"}
	}))
	rig := newM3Rig(t, workflow, itemWithRepos("item-1", "wf", "repo-a", "repo-b"))

	driveM3(t, rig, "item-1", func(*factoryv1.WorkItem) bool {
		return allReady(listWorkspaces(t, rig.c))
	})

	got := listWorkspaces(t, rig.c)
	if len(got) != 2 {
		t.Fatalf("workspaces = %d, want 2", len(got))
	}
	commits := map[string]string{}
	for _, ws := range got {
		if ws.Status.Phase != factoryv1.WorkspaceReady {
			t.Fatalf("workspace %s phase = %q, want Ready", ws.Name, ws.Status.Phase)
		}
		if !ownedBy(&ws, "item-1") {
			t.Fatalf("workspace %s is not owned by item-1: %+v", ws.Name, ws.OwnerReferences)
		}
		if ws.Status.BaseCommit == "" || ws.Status.Path == "" {
			t.Fatalf("workspace %s has no pinned commit/path: %+v", ws.Name, ws.Status)
		}
		commits[ws.Spec.RepositoryRef.Name] = ws.Status.BaseCommit
	}
	if commits["repo-a"] != "aaaa" || commits["repo-b"] != "bbbb" {
		t.Fatalf("pinned commits = %v", commits)
	}
}

// AC-M3-2: the item creates no AgentRun until every Workspace is Ready.
func TestAC_M3_2_NoRunBeforeWorkspacesAreReady(t *testing.T) {
	workflow := workflowOf("wf", stage("implement", func(s *factoryv1.StageSpec) {
		s.AgentRef = &factoryv1.LocalRef{Name: "developer"}
	}))
	rig := newM3Rig(t, workflow, itemWithRepos("item-1", "wf", "repo-a", "repo-b"))
	key := types.NamespacedName{Name: "item-1", Namespace: "default"}

	// Phase 1: only the engine runs, so the workspaces exist but are never prepared.
	for i := 0; i < 3; i++ {
		if _, err := rig.wi.Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
			t.Fatal(err)
		}
	}
	if runs := listAgentRuns(t, rig.c); len(runs) != 0 {
		t.Fatalf("agent runs = %d before the code state was pinned, want 0", len(runs))
	}
	if wss := listWorkspaces(t, rig.c); len(wss) != 2 {
		t.Fatalf("workspaces = %d, want 2", len(wss))
	}
	if got := getItem(t, rig.c, "item-1"); got.Status.Phase != factoryv1.WorkItemPhase("Running") || got.Status.Message != "waiting for the code state" {
		t.Fatalf("item phase/message = %q/%q, want Running/waiting for the code state", got.Status.Phase, got.Status.Message)
	}

	// Phase 2: prepare the workspaces; the engine then creates the run.
	driveM3(t, rig, "item-1", func(*factoryv1.WorkItem) bool {
		return len(listAgentRuns(t, rig.c)) >= 1
	})
	if runs := listAgentRuns(t, rig.c); len(runs) != 1 {
		t.Fatalf("agent runs = %d after the code state was pinned, want 1", len(runs))
	}
}

// AC-M3-3: every AgentRun the item creates carries the seed repository@baseCommit of the item's Workspaces, so all
// agents of an item see the same pinned code state.
func TestAC_M3_3_RunsCarryThePinnedSeed(t *testing.T) {
	workflow := workflowOf("wf",
		stage("implement", func(s *factoryv1.StageSpec) { s.AgentRef = &factoryv1.LocalRef{Name: "developer"} }),
		stage("review", func(s *factoryv1.StageSpec) { s.AgentRef = &factoryv1.LocalRef{Name: "reviewer"} }),
	)
	rig := newM3Rig(t, workflow, itemWithRepos("item-1", "wf", "repo-a", "repo-b"))
	rig.ar.Provider = doneFake()

	driveM3(t, rig, "item-1", func(*factoryv1.WorkItem) bool {
		return len(listAgentRuns(t, rig.c)) >= 2
	})

	runs := listAgentRuns(t, rig.c)
	if len(runs) != 2 {
		t.Fatalf("agent runs = %d, want 2", len(runs))
	}
	for _, run := range runs {
		seeds := map[string]factoryv1.Seed{}
		for _, s := range run.Spec.Seeds {
			seeds[s.Repository] = s
		}
		if seeds["repo-a"].Commit != "aaaa" || seeds["repo-b"].Commit != "bbbb" {
			t.Fatalf("run %s seeds = %+v, want repo-a@aaaa and repo-b@bbbb", run.Name, run.Spec.Seeds)
		}
		if seeds["repo-a"].Path == "" || seeds["repo-b"].Path == "" {
			t.Fatalf("run %s seeds carry no workspace path: %+v", run.Name, run.Spec.Seeds)
		}
	}
}

func doneFake() *runtimepkg.Fake {
	f := runtimepkg.NewFake()
	f.Done = true
	f.Result = runtimepkg.RunResult{Status: runtimepkg.RunSucceeded, Outcome: "pass"}
	return f
}

// AC-M3-4: the session materializes the pinned code state — a run inside the sandbox reads the pinned repository
// content that the item's Workspace pinned.
func TestAC_M3_4_SessionMaterializesPinnedCode(t *testing.T) {
	requireBwrap(t)
	nodePath, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not available; skipping the session materialization test")
	}
	nodePath, err = filepath.Abs(nodePath)
	if err != nil {
		t.Fatal(err)
	}
	binDir, err := filepath.Abs(filepath.Join("..", "..", "bin"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	socketPath := filepath.Join(binDir, "m3.sock")
	_ = os.Remove(socketPath)
	issuer := servicesOnSocket(t, socketPath)
	runner, err := filepath.Abs(filepath.Join("..", "..", "..", "dataplane", "src", "runner", "run.mjs"))
	if err != nil {
		t.Fatal(err)
	}

	// A real source repository with a known file at a known commit, materialized by the factory preparer.
	src, commit := sourceRepo(t)
	prepared, err := (&workspace.GitPreparer{Root: t.TempDir()}).Prepare(context.Background(), workspace.Request{
		Namespace: "default", WorkItem: "item-1",
		Repository: repository.Repository{Name: "pinned-repo", LocalPath: src},
	})
	if err != nil {
		t.Fatalf("prepare: %v", err)
	}
	if prepared.BaseCommit != commit {
		t.Fatalf("prepared commit = %q, want %q", prepared.BaseCommit, commit)
	}

	// A per-test sessions root: a persistent one lets the provider reattach to a previous run's result.json, so the
	// test would pass without executing. t.TempDir() makes the run genuinely execute every time.
	provider := backend.NewBwrapProvider(
		t.TempDir(),
		runner, nodePath, socketPath,
		[]string{filepath.Dir(nodePath), filepath.Dir(filepath.Dir(nodePath))},
	)
	session, err := provider.Create(context.Background(), runtimepkg.SessionSpec{Namespace: "default", WorkItem: "item-1"})
	if err != nil {
		t.Fatal(err)
	}
	token, err := issuer.Issue("run-m3", tokens.Grant{})
	if err != nil {
		t.Fatal(err)
	}
	handle, err := session.StartRun(context.Background(), runtimepkg.RunSpec{
		Protocol: runtimepkg.Protocol, Namespace: "default", Run: "run-m3",
		Task:  runtimepkg.Task{User: "read the pinned code"},
		Seeds: []runtimepkg.Seed{{Repository: "pinned-repo", Commit: prepared.BaseCommit, Path: prepared.Path}},
	}, runtimepkg.Secrets{ToolToken: token})
	if err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(90 * time.Second)
	for {
		res, done, err := handle.Poll(context.Background())
		if err != nil {
			t.Fatalf("poll: %v", err)
		}
		if done {
			if res.Status != runtimepkg.RunSucceeded {
				t.Fatalf("run status = %q (%s)", res.Status, res.Message)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for the run")
		}
		time.Sleep(200 * time.Millisecond)
	}

	events, err := handle.Events(context.Background(), 0)
	if err != nil {
		t.Fatal(err)
	}
	var contents []string
	for _, e := range events {
		contents = append(contents, e.Content)
	}
	joined := strings.Join(contents, "\n")
	if !strings.Contains(joined, "workspace: pinned-repo") {
		t.Fatalf("the run did not report the pinned repository: %s", joined)
	}
	if !strings.Contains(joined, "README: hello") {
		t.Fatalf("the run did not read the pinned README: %s", joined)
	}
}

// AC-M3-5: the factory no longer exposes read-only code tools; the run's pinned workspace is mounted read-only, so
// scoped code access is delegated to OpenCode's native file tools (C4, ADR-0119 §3).
func TestAC_M3_5_NoReadOnlyCodeToolsOnTheSurface(t *testing.T) {
	for _, d := range tools.NewSurface(nil).List() {
		switch d.Name {
		case "read_file", "list_files", "search_code":
			t.Fatalf("the factory must not expose the read-only code tool %q (ADR-0119 §3)", d.Name)
		}
	}
}
