// Acceptance tests for the run's writable checkout and the export that carries its change (C6, ADR-0121): the bwrap
// backend prepares a fresh, self-contained git checkout of the pinned repository as the run's working tree, the agent
// edits it inside the sandbox, and the run's export — a git bundle the control plane ingests as the candidate commit —
// is that checkout's diff. Registry: acceptance/criteria.yaml (ADR-0100).
package acceptance

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/agent"
	"github.com/ron96g/beltwise/controlplane/internal/backend"
	"github.com/ron96g/beltwise/controlplane/internal/controller"
	"github.com/ron96g/beltwise/controlplane/internal/ingest"
	"github.com/ron96g/beltwise/controlplane/internal/mcp"
	"github.com/ron96g/beltwise/controlplane/internal/proxy"
	"github.com/ron96g/beltwise/controlplane/internal/repository"
	runtimepkg "github.com/ron96g/beltwise/controlplane/internal/runtime"
	"github.com/ron96g/beltwise/controlplane/internal/tokens"
	"github.com/ron96g/beltwise/controlplane/internal/tools"
	"github.com/ron96g/beltwise/controlplane/internal/transcript"
	"github.com/ron96g/beltwise/controlplane/internal/workspace"
)

// The edit the scripted agent makes in the checkout: OpenCode's native `write` tool writes a file relative to its
// working directory (the run's checkout).
const checkoutEdit = "the implemented change\n"

// checkoutScript is the scripted model: it writes a file into the checkout, then finishes. The agent declares `write`
// (and `read`) so the factory's materialized permissions allow it.
func checkoutScript() []scriptedCall {
	return []scriptedCall{
		{name: "write", args: `{"path":"NOTES.md","content":` + strconv.Quote(checkoutEdit) + `}`},
		{name: "finish", args: `{"summary":"implemented the change"}`},
	}
}

// commitMessage is the message the scripted agent commits with (AC-C6-4).
const commitMessage = "Add GET /healthz"

// commitScript is the scripted model for an agent that **commits** its change (the normal case): it writes a file,
// commits it with git through OpenCode's `shell` tool (`git add -A && git commit`), then finishes. The agent declares
// `shell` so the factory's materialized permissions allow the commit.
func commitScript() []scriptedCall {
	command := "git add -A && git -c user.email=dev@example.com -c user.name=dev commit -q -m '" + commitMessage + "'"
	return []scriptedCall{
		{name: "write", args: `{"path":"NOTES.md","content":` + strconv.Quote(checkoutEdit) + `}`},
		{name: "shell", args: `{"command":` + strconv.Quote(command) + `}`},
		{name: "finish", args: `{"summary":"implemented the change"}`},
	}
}

// nodePath resolves the absolute node binary, skipping the test when node is unavailable.
func nodePath(t *testing.T) string {
	t.Helper()
	p, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not available; skipping the checkout acceptance test")
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		t.Fatal(err)
	}
	return abs
}

// serveScripted serves the model proxy (with the scripted upstream) and the MCP tool surface on a unix socket, exactly
// as the composition root does, and returns the run-scoped token issuer (the AC-M16-6 pattern).
func serveScripted(t *testing.T, socketPath string, upstream proxy.Upstream) tokens.Issuer {
	t.Helper()
	recorder := transcript.NewMemory()
	issuer := tokens.NewIssuer()
	mux := http.NewServeMux()
	mux.Handle("/v1/chat/completions", &proxy.ModelProxy{Tokens: issuer, Upstream: upstream, Recorder: recorder})
	// The factory always presents at least one tool; an empty surface would make the runner wait out its bounded MCP
	// tool-registration wait (15s per run) for a factory tool that never appears.
	surface := tools.NewSurface(recorder)
	surface.Register(mcp.Tool{Name: "noop", InputSchema: json.RawMessage(`{"type":"object"}`)},
		func(context.Context, string, json.RawMessage) (any, error) { return "ok", nil })
	mux.Handle("/mcp", &mcp.Server{Verifier: issuer, Surface: surface})
	listener, err := net.Listen("unix", socketPath)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = http.Serve(listener, mux) }()
	t.Cleanup(func() { _ = listener.Close() })
	return issuer
}

// testSocket is a unix socket path private to this test process: a fixed path in bin/ is shared by every concurrent
// `go test` of this package, and a second process removing and re-listening on it would take over the first's socket,
// so the first's run would reach a server that never issued its token and hang.
func testSocket(t *testing.T, name string) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "sf-sock-") // short: a unix socket path is limited to 108 bytes
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return filepath.Join(dir, name+".sock")
}

// checkoutProvider wires the real bwrap provider (the sandbox entrypoint is dataplane/runner.ts, the real OpenCode
// host) against the socket, binding node's directories so the SDK resolves inside the sandbox (ADR-0080 §7).
func checkoutProvider(t *testing.T, node, socketPath string) (*backend.BwrapProvider, string) {
	t.Helper()
	binDir, err := filepath.Abs(filepath.Join("..", "..", "bin"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	runner, err := filepath.Abs(filepath.Join("..", "..", "..", "dataplane", "runner.ts"))
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	provider := backend.NewBwrapProvider(root, runner, node, socketPath,
		[]string{filepath.Dir(node), filepath.Dir(filepath.Dir(node))})
	return provider, root
}

// checkoutRunSpec is the run job the provider executes: a `developer` agent that may edit the checkout.
func checkoutRunSpec(run string, seed runtimepkg.Seed) runtimepkg.RunSpec {
	return checkoutRunSpecTools(run, seed, []string{"read", "write"})
}

// checkoutRunSpecTools is checkoutRunSpec with an explicit tool set (the commit test also declares `shell`).
func checkoutRunSpecTools(run string, seed runtimepkg.Seed, tools []string) runtimepkg.RunSpec {
	return runtimepkg.RunSpec{
		Protocol: runtimepkg.Protocol, Namespace: "default", Run: run,
		Task:     runtimepkg.Task{User: "implement the change in the checkout"},
		MaxSteps: 40, TTLSeconds: 900,
		Model: runtimepkg.ModelEndpoint{Name: "tier:coding"},
		Agent: runtimepkg.Agent{ID: "developer", System: "You are the developer.", Mode: "primary", Steps: 40, Tools: tools},
		Seeds: []runtimepkg.Seed{seed},
	}
}

// AC-C6-1: the bwrap backend prepares the run's working tree as a writable, self-contained checkout of the run's
// pinned seed at the pinned commit (ADR-0121): the agent writes a file into it inside the sandbox, the checkout's
// history is rooted at the pinned commit, and it carries no remote and no alternates (rules 16/19).
func TestAC_C6_1_RunGetsAWritableCheckout(t *testing.T) {
	requireBwrap(t)
	node := nodePath(t)
	socketPath := testSocket(t, "checkout-c6-1")
	issuer := serveScripted(t, socketPath, &scriptedUpstream{script: checkoutScript()})

	provider, root := checkoutProvider(t, node, socketPath)

	src, commit := sourceRepo(t)
	prepared, err := (&workspace.GitPreparer{Root: t.TempDir()}).Prepare(context.Background(), workspace.Request{
		Namespace: "default", WorkItem: "item-1",
		Repository: repository.Repository{Name: "pinned-repo", LocalPath: src},
	})
	if err != nil {
		t.Fatalf("prepare: %v", err)
	}

	session, err := provider.Create(context.Background(), runtimepkg.SessionSpec{Namespace: "default", WorkItem: "item-1"})
	if err != nil {
		t.Fatal(err)
	}
	token, err := issuer.Issue("run-c6-1", tokens.Grant{})
	if err != nil {
		t.Fatal(err)
	}
	handle, err := session.StartRun(context.Background(),
		checkoutRunSpec("run-c6-1", runtimepkg.Seed{Repository: "pinned-repo", Commit: prepared.BaseCommit, Path: prepared.Path}),
		runtimepkg.Secrets{ModelToken: token, ToolToken: token})
	if err != nil {
		t.Fatal(err)
	}
	waitForRun(t, handle)

	runDir := filepath.Join(root, "default", "item-1", "run-c6-1")
	// The agent's edit landed in the run's checkout: the working tree is writable inside the sandbox.
	if got, err := os.ReadFile(filepath.Join(runDir, "NOTES.md")); err != nil || string(got) != checkoutEdit {
		t.Fatalf("the agent's edit is not in the run's checkout (err=%v, content=%q)", err, got)
	}
	// The checkout is a real git work tree whose history is rooted at the pinned commit: the export's parent is the
	// item's code state, so a candidate commit can be published against it.
	if parent := trim(gitRun(t, runDir, "rev-parse", "HEAD^")); parent != commit {
		t.Fatalf("the run's checkout parent = %q, want the pinned commit %q", parent, commit)
	}
	// No leak: the checkout is self-contained — no remote pointing back at the factory's checkout, no borrowed objects.
	if remotes := trim(gitRun(t, runDir, "remote")); remotes != "" {
		t.Fatalf("the run's checkout has a remote (%q); it must be self-contained (rule 16/19)", remotes)
	}
	if _, err := os.Stat(filepath.Join(runDir, ".git", "objects", "info", "alternates")); !os.IsNotExist(err) {
		t.Fatalf("the run's checkout borrows objects from the factory's checkout (alternates present, err=%v)", err)
	}
}

// AC-C6-3: an agent stage that edits the checkout exports a candidate commit whose tree carries the edit and whose
// parent is the pinned commit, and the item records that commit as its `candidateCommit` (ADR-0121, ADR-0103 §3).
func TestAC_C6_3_AgentEditBecomesTheCandidate(t *testing.T) {
	requireBwrap(t)
	node := nodePath(t)
	socketPath := testSocket(t, "checkout-c6-3")
	issuer := serveScripted(t, socketPath, &scriptedUpstream{script: checkoutScript()})
	provider, _ := checkoutProvider(t, node, socketPath)
	mirror := t.TempDir()

	src, commit := sourceRepo(t)
	scheme := testScheme(t)
	workflow := workflowOf("wf", stage("implement", func(s *factoryv1.StageSpec) {
		s.AgentRef = &factoryv1.LocalRef{Name: "developer"}
	}))
	developer := &factoryv1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "developer", Namespace: "default"},
		Spec:       factoryv1.AgentSpec{Role: "Developer", Prompt: "You implement the change.", Tools: []string{"read", "write"}},
	}
	c := testClient(t, scheme, workflow, developer, itemWithRepos("item-1", "wf", "repo-a"))

	ws := &controller.WorkspaceReconciler{
		Client: c, Scheme: scheme,
		Resolver: &repository.MemoryResolver{Repos: map[string]repository.Repository{
			"repo-a": {Name: "repo-a", LocalPath: src},
		}},
		Preparer: &workspace.GitPreparer{Root: t.TempDir()},
	}
	ar := &controller.AgentRunReconciler{
		Client: c, Scheme: scheme,
		Provider: provider, Ingestor: &ingest.GitBundleIngest{Root: mirror},
		Recorder: transcript.NewMemory(), Tokens: issuer,
		Agents: &agent.K8sResolver{Client: c, Namespace: "default"},
	}
	wi := &controller.WorkItemReconciler{Client: c, Scheme: scheme}

	key := types.NamespacedName{Name: "item-1", Namespace: "default"}
	deadline := time.Now().Add(180 * time.Second)
	for {
		if _, err := wi.Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
			t.Fatalf("workitem reconcile: %v", err)
		}
		for _, w := range listWorkspaces(t, c) {
			if _, err := ws.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: w.Name, Namespace: "default"}}); err != nil {
				t.Fatalf("workspace reconcile: %v", err)
			}
		}
		for _, run := range listAgentRuns(t, c) {
			if _, err := ar.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: run.Name, Namespace: "default"}}); err != nil {
				t.Fatalf("agentrun reconcile: %v", err)
			}
		}
		if got := getItem(t, c, "item-1"); got.Status.CandidateCommit != "" {
			break
		}
		if time.Now().After(deadline) {
			item := getItem(t, c, "item-1")
			runs := listAgentRuns(t, c)
			t.Fatalf("timed out; item phase=%q message=%q candidate=%q, runs=%+v", item.Status.Phase, item.Status.Message, item.Status.CandidateCommit, runs)
		}
		time.Sleep(200 * time.Millisecond)
	}

	runs := listAgentRuns(t, c)
	if len(runs) != 1 {
		t.Fatalf("agent runs = %d, want 1", len(runs))
	}
	got := getItem(t, c, "item-1")
	if runs[0].Status.ExportRef == "" || runs[0].Status.ExportRef != got.Status.CandidateCommit {
		t.Fatalf("exportRef = %q, candidateCommit = %q, want the same non-empty commit", runs[0].Status.ExportRef, got.Status.CandidateCommit)
	}

	// The ingested commit's tree carries the agent's edit and its history is rooted at the pinned commit.
	repoDir := filepath.Join(mirror, runs[0].Name)
	have := trim(gitRun(t, repoDir, "rev-parse", "FETCH_HEAD"))
	if have != got.Status.CandidateCommit {
		t.Fatalf("mirror commit = %q, candidateCommit = %q", have, got.Status.CandidateCommit)
	}
	tree := gitRun(t, repoDir, "ls-tree", "-r", "--name-only", have)
	if !strings.Contains(tree, "NOTES.md") {
		t.Fatalf("the candidate's tree does not carry the agent's edit: %s", tree)
	}
	if content := trim(gitRun(t, repoDir, "show", have+":NOTES.md")); content != trim(checkoutEdit) {
		t.Fatalf("NOTES.md content = %q, want %q", content, trim(checkoutEdit))
	}
	if parent := trim(gitRun(t, repoDir, "rev-parse", have+"^")); parent != commit {
		t.Fatalf("the candidate's parent = %q, want the pinned commit %q", parent, commit)
	}
	// The factory's delivery files are never part of the candidate.
	for _, delivery := range []string{"agent.json", "profile.json", "result.json", "outcomes.json", "repositories.json", ".opencode/agents/developer.md"} {
		if strings.Contains(tree, delivery) {
			t.Fatalf("the candidate carries the delivery file %q: %s", delivery, tree)
		}
	}
}

// AC-C6-4: an agent that **commits** its change in the checkout (the normal case) still produces the item's candidate
// commit: the export is the checkout's change **relative to the pinned base**, so a committed change is not invisible
// (ADR-0122 §2). The live bug was that `GitExporter` only exported uncommitted changes, so an agent that committed got
// no candidate commit.
func TestAC_C6_4_AgentCommitBecomesTheCandidate(t *testing.T) {
	requireBwrap(t)
	node := nodePath(t)
	socketPath := testSocket(t, "checkout-c6-4")
	issuer := serveScripted(t, socketPath, &scriptedUpstream{script: commitScript()})
	provider, _ := checkoutProvider(t, node, socketPath)
	mirror := t.TempDir()

	src, commit := sourceRepo(t)
	scheme := testScheme(t)
	workflow := workflowOf("wf", stage("implement", func(s *factoryv1.StageSpec) {
		s.AgentRef = &factoryv1.LocalRef{Name: "developer"}
	}))
	developer := &factoryv1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "developer", Namespace: "default"},
		Spec:       factoryv1.AgentSpec{Role: "Developer", Prompt: "You implement the change.", Tools: []string{"read", "write", "shell"}},
	}
	c := testClient(t, scheme, workflow, developer, itemWithRepos("item-1", "wf", "repo-a"))

	ws := &controller.WorkspaceReconciler{
		Client: c, Scheme: scheme,
		Resolver: &repository.MemoryResolver{Repos: map[string]repository.Repository{
			"repo-a": {Name: "repo-a", LocalPath: src},
		}},
		Preparer: &workspace.GitPreparer{Root: t.TempDir()},
	}
	ar := &controller.AgentRunReconciler{
		Client: c, Scheme: scheme,
		Provider: provider, Ingestor: &ingest.GitBundleIngest{Root: mirror},
		Recorder: transcript.NewMemory(), Tokens: issuer,
		Agents: &agent.K8sResolver{Client: c, Namespace: "default"},
	}
	wi := &controller.WorkItemReconciler{Client: c, Scheme: scheme}

	key := types.NamespacedName{Name: "item-1", Namespace: "default"}
	deadline := time.Now().Add(180 * time.Second)
	for {
		if _, err := wi.Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
			t.Fatalf("workitem reconcile: %v", err)
		}
		for _, w := range listWorkspaces(t, c) {
			if _, err := ws.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: w.Name, Namespace: "default"}}); err != nil {
				t.Fatalf("workspace reconcile: %v", err)
			}
		}
		for _, run := range listAgentRuns(t, c) {
			if _, err := ar.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: run.Name, Namespace: "default"}}); err != nil {
				t.Fatalf("agentrun reconcile: %v", err)
			}
		}
		if got := getItem(t, c, "item-1"); got.Status.CandidateCommit != "" {
			break
		}
		if time.Now().After(deadline) {
			item := getItem(t, c, "item-1")
			runs := listAgentRuns(t, c)
			t.Fatalf("timed out; item phase=%q message=%q candidate=%q, runs=%+v", item.Status.Phase, item.Status.Message, item.Status.CandidateCommit, runs)
		}
		time.Sleep(200 * time.Millisecond)
	}

	runs := listAgentRuns(t, c)
	if len(runs) != 1 {
		t.Fatalf("agent runs = %d, want 1", len(runs))
	}
	got := getItem(t, c, "item-1")
	if runs[0].Status.ExportRef == "" || runs[0].Status.ExportRef != got.Status.CandidateCommit {
		t.Fatalf("exportRef = %q, candidateCommit = %q, want the same non-empty commit", runs[0].Status.ExportRef, got.Status.CandidateCommit)
	}

	// The candidate is the agent's **own** commit (its message is preserved, so the export is not a factory squash),
	// its tree carries the agent's committed change, and its history is rooted at the pinned commit.
	repoDir := filepath.Join(mirror, runs[0].Name)
	have := trim(gitRun(t, repoDir, "rev-parse", "FETCH_HEAD"))
	if have != got.Status.CandidateCommit {
		t.Fatalf("mirror commit = %q, candidateCommit = %q", have, got.Status.CandidateCommit)
	}
	if subject := trim(gitRun(t, repoDir, "log", "-1", "--format=%s", have)); subject != commitMessage {
		t.Fatalf("the candidate's subject = %q, want the agent's commit %q", subject, commitMessage)
	}
	tree := gitRun(t, repoDir, "ls-tree", "-r", "--name-only", have)
	if !strings.Contains(tree, "NOTES.md") {
		t.Fatalf("the candidate's tree does not carry the agent's committed change: %s", tree)
	}
	if content := trim(gitRun(t, repoDir, "show", have+":NOTES.md")); content != trim(checkoutEdit) {
		t.Fatalf("NOTES.md content = %q, want %q", content, trim(checkoutEdit))
	}
	if parent := trim(gitRun(t, repoDir, "rev-parse", have+"^")); parent != commit {
		t.Fatalf("the candidate's parent = %q, want the pinned commit %q", parent, commit)
	}
	// The factory's delivery files are never part of the candidate, even though the agent committed with `git add -A`.
	for _, delivery := range []string{"agent.json", "profile.json", "result.json", "outcomes.json", "repositories.json", ".opencode/agents/developer.md"} {
		if strings.Contains(tree, delivery) {
			t.Fatalf("the candidate carries the delivery file %q: %s", delivery, tree)
		}
	}
}

// AC-C6-5: a later run starts from the item's current candidate — the code-review run's checkout is at the commit the
// implement run exported (so the reviewer sees the code the implementer wrote), and a re-run of the implementing stage
// starts from that candidate too. The run job is the proof: its seed's commit is the candidate (not the pinned base)
// and its path is the factory mirror the candidate was ingested into (ADR-0127). This is the live bug — the review
// checked out the base `63bfc15`, could not see the implementer's `27222f4`, requested changes, and the loop spun to
// its limit.
func TestAC_C6_5_LaterRunStartsFromTheCandidate(t *testing.T) {
	src, base, candidate := candidateRepo(t)
	bundle := filepath.Join(t.TempDir(), "export.bundle")
	gitRun(t, src, "bundle", "create", "-q", bundle, "refs/heads/main")

	scheme := testScheme(t)
	workflow := workflowOf("wf",
		stage("implement", func(s *factoryv1.StageSpec) { s.AgentRef = &factoryv1.LocalRef{Name: "developer"} }),
		stage("code-review", func(s *factoryv1.StageSpec) {
			s.AgentRef = &factoryv1.LocalRef{Name: "reviewer"}
			// A changes-requested review loops the item back to implement, bounded (ADR-0117 §4).
			s.Loop = &factoryv1.StageLoopSpec{
				Goto: "implement", MaxAttempts: 3,
				When: &factoryv1.LoopWhenSpec{Outcome: "changes-requested"},
			}
		}),
	)
	c := testClient(t, scheme, workflow,
		stepAgent("developer", "You implement the change.", "coding"),
		stepAgent("reviewer", "You review the change.", "coding"),
		itemWithRepos("item-1", "wf", "repo-a"),
	)
	mirror := t.TempDir()

	ws := &controller.WorkspaceReconciler{
		Client: c, Scheme: scheme,
		Resolver: &repository.MemoryResolver{Repos: map[string]repository.Repository{
			"repo-a": {Name: "repo-a", LocalPath: src, DefaultBranch: base},
		}},
		Preparer: &workspace.GitPreparer{Root: t.TempDir()},
	}
	mirrors := &ingest.GitBundleIngest{Root: mirror}
	dp := runtimepkg.NewFake()
	dp.Done = true
	dp.Result = runtimepkg.RunResult{Status: runtimepkg.RunSucceeded, Outcome: "pass"}
	dp.Export = runtimepkg.Export{Path: bundle, Ref: "refs/heads/main"}
	// The first code review requests changes (the loop fires); the second approves (the item finishes).
	dp.Results = map[string]runtimepkg.RunResult{
		"item-1-code-review-r2": {Status: runtimepkg.RunSucceeded, Outcome: "changes-requested"},
		"item-1-code-review-r4": {Status: runtimepkg.RunSucceeded, Outcome: "approve"},
	}
	ar := &controller.AgentRunReconciler{
		Client: c, Scheme: scheme, Provider: dp,
		Ingestor: mirrors, Mirror: mirrors,
		Agents: &agent.K8sResolver{Client: c, Namespace: "default"},
	}
	wi := &controller.WorkItemReconciler{Client: c, Scheme: scheme}

	got := driveEngine(t, c, wi, ws, ar, "item-1")
	if got.Status.Phase != factoryv1.WorkItemPhase("Done") {
		t.Fatalf("phase = %q, want Done: stage=%q message=%q", got.Status.Phase, got.Status.Stage, got.Status.Message)
	}
	if got.Status.CandidateCommit != candidate {
		t.Fatalf("candidateCommit = %q, want the implementer's commit %q", got.Status.CandidateCommit, candidate)
	}

	// The implement run starts from the pinned base: there is no candidate yet.
	impl := recordedRunSpec(t, dp, "item-1-implement-r1")
	if len(impl.Seeds) != 1 || impl.Seeds[0].Commit != base {
		t.Fatalf("implement run seed = %+v, want the pinned base %q", impl.Seeds, base)
	}

	// The code-review run's checkout is at the candidate the implementer exported — not the base — so the reviewer sees
	// the change; its seed path is the factory mirror the candidate was ingested into (never the read-only workspace).
	for _, name := range []string{"item-1-code-review-r2", "item-1-code-review-r4"} {
		review := recordedRunSpec(t, dp, name)
		if len(review.Seeds) != 1 || review.Seeds[0].Commit != candidate {
			t.Fatalf("%s seed = %+v, want the candidate %q (the review must not check out the base)", name, review.Seeds, candidate)
		}
		if filepath.Dir(review.Seeds[0].Path) != mirror {
			t.Fatalf("%s seed path = %q, want a factory mirror under %q", name, review.Seeds[0].Path, mirror)
		}
	}

	// A re-run of the implementing stage (the loop sent the item back) also starts from the candidate, so it builds on
	// the code already there instead of reproducing the base.
	rerun := recordedRunSpec(t, dp, "item-1-implement-r3")
	if len(rerun.Seeds) != 1 || rerun.Seeds[0].Commit != candidate {
		t.Fatalf("re-run implement seed = %+v, want the candidate %q", rerun.Seeds, candidate)
	}

	// The candidate is genuinely in the mirror the review run was seeded from: the reviewer's checkout would carry the
	// implementer's file (the mirror is a clonable repository at the candidate, not just an object store).
	mirrorDir := recordedRunSpec(t, dp, "item-1-code-review-r2").Seeds[0].Path
	if tree := gitRun(t, mirrorDir, "show", "--stat", "--oneline", candidate); !strings.Contains(tree, "NOTES.md") {
		t.Fatalf("the candidate in the review's mirror does not carry the implementer's change:\n%s", tree)
	}
}

// TestAC_C6_5_ReviewCheckoutIsAtTheCandidate proves the same thing against the **real** bwrap backend: after an
// implementing run exports a change, a code-review run's writable checkout is **at the implementer's candidate commit**
// — the reviewer can see the change — so a review is a review of the code that was written (ADR-0127). A second run
// that makes no new change exports nothing, so the review does not move the item's candidate.
func TestAC_C6_5_ReviewCheckoutIsAtTheCandidate(t *testing.T) {
	requireBwrap(t)
	node := nodePath(t)
	socketPath := testSocket(t, "checkout-c6-5")
	issuer := serveScripted(t, socketPath, &scriptedUpstream{script: checkoutScript()})
	provider, root := checkoutProvider(t, node, socketPath)
	mirrorRoot := t.TempDir()

	// The item's workspace is pinned at the base; the implement run works from it, the review run from the candidate.
	src, _ := sourceRepo(t)
	prepared, err := (&workspace.GitPreparer{Root: t.TempDir()}).Prepare(context.Background(), workspace.Request{
		Namespace: "default", WorkItem: "item-1",
		Repository: repository.Repository{Name: "repo-a", LocalPath: src},
	})
	if err != nil {
		t.Fatalf("prepare: %v", err)
	}
	ctx := context.Background()
	session, err := provider.Create(ctx, runtimepkg.SessionSpec{Namespace: "default", WorkItem: "item-1"})
	if err != nil {
		t.Fatal(err)
	}
	mirrors := &ingest.GitBundleIngest{Root: mirrorRoot}

	// The implement run writes a change; its export is ingested as the item's candidate (ADR-0122, ADR-0080 §13).
	implToken, _ := issuer.Issue("run-implement", tokens.Grant{})
	impl, err := session.StartRun(ctx,
		checkoutRunSpec("run-implement", runtimepkg.Seed{Repository: "repo-a", Commit: prepared.BaseCommit, Path: prepared.Path}),
		runtimepkg.Secrets{ModelToken: implToken, ToolToken: implToken})
	if err != nil {
		t.Fatal(err)
	}
	waitForRun(t, impl)
	exp, err := impl.Export(ctx)
	if err != nil || exp.Path == "" {
		t.Fatalf("the implement run exported nothing (err=%v, export=%+v)", err, exp)
	}
	candidate, err := mirrors.Ingest(ctx, "run-implement", exp)
	if err != nil {
		t.Fatalf("ingest the implement export: %v", err)
	}

	// The review run is seeded from the mirror at the candidate — the code the implementer wrote (ADR-0127).
	mirrorDir, err := mirrors.Locate(ctx, candidate)
	if err != nil {
		t.Fatalf("locate the candidate's mirror: %v", err)
	}
	reviewToken, _ := issuer.Issue("run-review", tokens.Grant{})
	review, err := session.StartRun(ctx,
		checkoutRunSpec("run-review", runtimepkg.Seed{Repository: "repo-a", Commit: candidate, Path: mirrorDir}),
		runtimepkg.Secrets{ModelToken: reviewToken, ToolToken: reviewToken})
	if err != nil {
		t.Fatal(err)
	}
	waitForRun(t, review)

	// The review's checkout is at the candidate and carries the implementer's change: the reviewer can see it. It is a
	// self-contained checkout (no remote), and because it made no new change it exported nothing — the candidate is
	// unchanged.
	reviewDir := filepath.Join(root, "default", "item-1", "run-review")
	if head := trim(gitRun(t, reviewDir, "rev-parse", "HEAD")); head != candidate {
		t.Fatalf("the review's checkout HEAD = %q, want the implementer's candidate %q", head, candidate)
	}
	if got, err := os.ReadFile(filepath.Join(reviewDir, "NOTES.md")); err != nil || string(got) != checkoutEdit {
		t.Fatalf("the review's checkout does not carry the implementer's change (err=%v, content=%q)", err, got)
	}
	if remotes := trim(gitRun(t, reviewDir, "remote")); remotes != "" {
		t.Fatalf("the review's checkout has a remote (%q); it must be self-contained", remotes)
	}
	if _, err := os.Stat(filepath.Join(reviewDir, "export.bundle")); !os.IsNotExist(err) {
		t.Fatalf("a review that changed nothing exported a bundle (err=%v); the candidate must be unchanged", err)
	}
}

// AC-C6-6: a run's base is resolved at run START from the item's current candidate, not frozen when the run is created.
// The engine creates a run once (a deterministic name) and the export that becomes the candidate lands afterwards, so a
// run that exists before an earlier run exported — but starts after — must check out that earlier run's commit, not the
// pinned base. A creation-time snapshot left every later run on the base (the live bug: the U2 and code-review runs
// reviewed the pinned base, never the implementer's commit; ADR-0127).
func TestAC_C6_6_RunStartedAfterAnExportUsesTheCandidate(t *testing.T) {
	src, base, candidate := candidateRepo(t)
	bundle := filepath.Join(t.TempDir(), "export.bundle")
	gitRun(t, src, "bundle", "create", "-q", bundle, "refs/heads/main")

	// The earlier run's export was ingested into a factory mirror: the item's candidate's objects are locatable there.
	mirror := t.TempDir()
	mirrors := &ingest.GitBundleIngest{Root: mirror}
	if got, err := mirrors.Ingest(context.Background(), "run-earlier", runtimepkg.Export{Path: bundle, Ref: "refs/heads/main"}); err != nil || got != candidate {
		t.Fatalf("ingest the earlier run's export: %v (got %q, want %q)", err, got, candidate)
	}

	scheme := testScheme(t)
	workflow := workflowOf("wf",
		stage("implement", func(s *factoryv1.StageSpec) { s.AgentRef = &factoryv1.LocalRef{Name: "developer"} }),
		stage("code-review", func(s *factoryv1.StageSpec) { s.AgentRef = &factoryv1.LocalRef{Name: "reviewer"} }),
	)
	c := testClient(t, scheme, workflow,
		stepAgent("developer", "You implement the change.", "coding"),
		stepAgent("reviewer", "You review the change.", "coding"),
		itemWithRepos("item-1", "wf", "repo-a"),
	)
	ws := &controller.WorkspaceReconciler{
		Client: c, Scheme: scheme,
		Resolver: &repository.MemoryResolver{Repos: map[string]repository.Repository{
			"repo-a": {Name: "repo-a", LocalPath: src, DefaultBranch: base},
		}},
		Preparer: &workspace.FakePreparer{Root: t.TempDir()},
	}
	dp := runtimepkg.NewFake()
	dp.Done = true
	dp.Result = runtimepkg.RunResult{Status: runtimepkg.RunSucceeded, Outcome: "pass"}
	ar := &controller.AgentRunReconciler{
		Client: c, Scheme: scheme, Provider: dp, Ingestor: mirrors, Mirror: mirrors,
		Agents: &agent.K8sResolver{Client: c, Namespace: "default"},
	}
	wi := &controller.WorkItemReconciler{Client: c, Scheme: scheme}
	ctx := context.Background()
	key := types.NamespacedName{Name: "item-1", Namespace: "default"}

	// Drive the engine until it has created the implement run — but do NOT reconcile the AgentRun, so the run exists and
	// has not started. This is the moment before the export lands: the run was created while the item had no candidate.
	var run factoryv1.AgentRun
	for i := 0; i < 50 && run.Name == ""; i++ {
		if _, err := wi.Reconcile(ctx, ctrl.Request{NamespacedName: key}); err != nil {
			t.Fatalf("workitem reconcile: %v", err)
		}
		for _, w := range listWorkspaces(t, c) {
			if _, err := ws.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Name: w.Name, Namespace: "default"}}); err != nil {
				t.Fatalf("workspace reconcile: %v", err)
			}
		}
		if runs := listAgentRuns(t, c); len(runs) > 0 {
			run = runs[0]
		}
	}
	if run.Name == "" {
		t.Fatal("the engine created no implement run")
	}
	if _, started := dp.Spec("default", "item-1", run.Name); started {
		t.Fatalf("run %s started before the export landed", run.Name)
	}

	// The earlier run's export lands: the item now has a candidate. The run starts only afterwards.
	item := getItem(t, c, "item-1")
	item.Status.CandidateCommit = candidate
	if err := c.Status().Update(ctx, item); err != nil {
		t.Fatalf("set the item's candidate: %v", err)
	}
	if _, err := ar.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Name: run.Name, Namespace: "default"}}); err != nil {
		t.Fatalf("agentrun reconcile: %v", err)
	}

	// The run started from the candidate — the earlier run's commit, from the factory mirror — not the pinned base.
	spec, ok := dp.Spec("default", "item-1", run.Name)
	if !ok {
		t.Fatalf("run %s did not start", run.Name)
	}
	if len(spec.Seeds) != 1 || spec.Seeds[0].Commit != candidate {
		t.Fatalf("run seed = %+v, want the candidate %q (not the pinned base %q)", spec.Seeds, candidate, base)
	}
	if spec.Seeds[0].Path != filepath.Join(mirror, "run-earlier") {
		t.Fatalf("run seed path = %q, want the factory mirror holding the candidate", spec.Seeds[0].Path)
	}
	if got := getRun(t, c, run.Name); got.Status.BaseCommit != candidate {
		t.Fatalf("run status.baseCommit = %q, want the candidate %q", got.Status.BaseCommit, candidate)
	}
}

// candidateRepo creates a repository with a pinned base commit and a later commit — the change an implementing run
// exports — returning the directory, the base commit and the candidate commit.
func candidateRepo(t *testing.T) (dir, base, candidate string) {
	t.Helper()
	dir = t.TempDir()
	gitRun(t, dir, "init", "-q", "-b", "main", ".")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, dir, "add", "-A")
	gitRun(t, dir, "-c", "user.email=t@example.com", "-c", "user.name=test", "commit", "-q", "-m", "base")
	base = trim(gitRun(t, dir, "rev-parse", "HEAD"))
	if err := os.WriteFile(filepath.Join(dir, "NOTES.md"), []byte("the implementer's change\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, dir, "add", "-A")
	gitRun(t, dir, "-c", "user.email=t@example.com", "-c", "user.name=test", "commit", "-q", "-m", "implement")
	candidate = trim(gitRun(t, dir, "rev-parse", "HEAD"))
	return dir, base, candidate
}

// recordedRunSpec returns the run job the fake data plane recorded for a run, failing the test if it never started.
func recordedRunSpec(t *testing.T, dp *runtimepkg.Fake, run string) runtimepkg.RunSpec {
	t.Helper()
	spec, ok := dp.Spec("default", "item-1", run)
	if !ok {
		t.Fatalf("the fake data plane never started run %q", run)
	}
	return spec
}

// driveEngine reconciles the item, its workspaces and its runs until the item reaches a terminal phase — the
// level-triggered drive the engine relies on.
func driveEngine(t *testing.T, c client.Client, wi *controller.WorkItemReconciler, ws *controller.WorkspaceReconciler, ar *controller.AgentRunReconciler, name string) *factoryv1.WorkItem {
	t.Helper()
	key := types.NamespacedName{Name: name, Namespace: "default"}
	for i := 0; i < 200; i++ {
		if _, err := wi.Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
			t.Fatalf("workitem reconcile: %v", err)
		}
		for _, w := range listWorkspaces(t, c) {
			if _, err := ws.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: w.Name, Namespace: "default"}}); err != nil {
				t.Fatalf("workspace reconcile: %v", err)
			}
		}
		for _, run := range listAgentRuns(t, c) {
			if _, err := ar.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: run.Name, Namespace: "default"}}); err != nil {
				t.Fatalf("agentrun reconcile: %v", err)
			}
		}
		switch got := getItem(t, c, name); got.Status.Phase {
		case factoryv1.WorkItemPhase("Done"), factoryv1.WorkItemPhase("Failed"), factoryv1.WorkItemPhase("Closed"):
			return got
		}
	}
	t.Fatalf("the item did not converge: %+v", getItem(t, c, name))
	return nil
}

// waitForRun polls the run handle until it finishes, failing the test on a non-succeeded run or a timeout.
func waitForRun(t *testing.T, handle runtimepkg.Run) {
	t.Helper()
	deadline := time.Now().Add(180 * time.Second)
	for {
		res, done, err := handle.Poll(context.Background())
		if err != nil {
			t.Fatalf("poll: %v", err)
		}
		if done {
			if res.Status != runtimepkg.RunSucceeded {
				t.Fatalf("run status = %q (%s)", res.Status, res.Message)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for the run")
		}
		time.Sleep(200 * time.Millisecond)
	}
}
