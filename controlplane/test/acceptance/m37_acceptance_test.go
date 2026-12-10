// Acceptance tests for M37 — the factory addresses review feedback on the pull request it opened (ADR-0161). A fake
// GitHub HTTP server, the real engine, run, outbox and approval controllers over the fake client, a fake data plane and
// a recording branch pusher. Registry: acceptance/criteria.yaml.
package acceptance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/checks"
	"github.com/ron96g/beltwise/controlplane/internal/controller"
	"github.com/ron96g/beltwise/controlplane/internal/gate"
	"github.com/ron96g/beltwise/controlplane/internal/outbox"
	"github.com/ron96g/beltwise/controlplane/internal/prfeedback"
	"github.com/ron96g/beltwise/controlplane/internal/repository"
	"github.com/ron96g/beltwise/controlplane/internal/reviewmarker"
	runtimepkg "github.com/ron96g/beltwise/controlplane/internal/runtime"
	"github.com/ron96g/beltwise/controlplane/internal/source"
	"github.com/ron96g/beltwise/controlplane/internal/watch"
	"github.com/ron96g/beltwise/controlplane/internal/workflow"
	"github.com/ron96g/beltwise/controlplane/internal/workspace"
)

// fakeForge is a GitHub serving the item's pull request #7 of acme/app.
type fakeForge struct {
	mu        sync.Mutex
	state     string // open, merged, closed
	reviews   []map[string]any
	comments  []map[string]any
	resolved  map[int64]bool
	opened    int
	openFail  int // HTTP status the next pull request open returns (0 = success)
	openBody  string
	existing  bool // an open PR for the branch already exists (a lost earlier delivery opened it)
	statusErr string
	openCalls int
	replies   map[string]int
	comment   map[string]int
	lastReply []string
	// openedBody and patches record the pull request's description as opened and as rewritten (ADR-0166).
	openedBody map[string]any
	patches    []map[string]any
}

func newFakeForge() *fakeForge {
	return &fakeForge{state: "open", resolved: map[int64]bool{}, replies: map[string]int{}, comment: map[string]int{}}
}

func (f *fakeForge) handler(t *testing.T) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		write := func(v any) { _ = json.NewEncoder(w).Encode(v) }
		p := r.URL.Path
		switch {
		case r.Method == http.MethodGet && p == "/repos/acme/app/pulls":
			if f.existing && r.URL.Query().Get("head") == "acme:factory/item-1" {
				write([]map[string]any{{"number": 7, "html_url": "https://github.example/acme/app/pull/7"}})
				return
			}
			write([]any{})
		case r.Method == http.MethodPost && p == "/repos/acme/app/pulls":
			f.openCalls++
			if f.openFail != 0 {
				body := f.openBody
				if body == "" {
					body = `{"message":"nope"}`
				}
				if strings.Contains(body, "already exists") {
					f.existing = true
				}
				http.Error(w, body, f.openFail)
				return
			}
			f.opened++
			f.existing = true
			_ = json.NewDecoder(r.Body).Decode(&f.openedBody)
			write(map[string]any{"number": 7, "html_url": "https://github.example/acme/app/pull/7"})
		case r.Method == http.MethodPatch && p == "/repos/acme/app/pulls/7":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			f.patches = append(f.patches, body)
			write(map[string]any{"number": 7})
		case r.Method == http.MethodGet && p == "/repos/acme/app/pulls/7" && f.statusErr != "":
			http.Error(w, f.statusErr, http.StatusBadGateway)
		case r.Method == http.MethodGet && p == "/repos/acme/app/pulls/7":
			write(map[string]any{"state": map[bool]string{true: "closed", false: "open"}[f.state != "open"], "merged": f.state == "merged",
				"html_url": "https://github.example/acme/app/pull/7", "head": map[string]string{"sha": "x", "ref": "factory/item-1"}})
		case p == "/repos/acme/app/pulls/7/reviews":
			write(f.reviews)
		case r.Method == http.MethodGet && p == "/repos/acme/app/pulls/7/comments":
			write(f.comments)
		case r.Method == http.MethodGet && p == "/repos/acme/app/issues/7/comments":
			write([]any{})
		case r.Method == http.MethodPost && p == "/repos/acme/app/issues/7/comments":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			f.comment[p]++
			f.lastReply = append(f.lastReply, body["body"])
			write(map[string]any{"id": 900})
		case r.Method == http.MethodPost && strings.HasPrefix(p, "/repos/acme/app/pulls/7/comments/") && strings.HasSuffix(p, "/replies"):
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			f.replies[p]++
			f.lastReply = append(f.lastReply, body["body"])
			write(map[string]any{"id": 901})
		case strings.HasSuffix(p, "/check-runs"):
			write(map[string]any{"check_runs": []any{}})
		case strings.HasPrefix(p, "/repos/acme/app/commits/") && strings.HasSuffix(p, "/status"):
			write(map[string]any{"statuses": []any{}})
		case p == "/graphql":
			var nodes []map[string]any
			for _, c := range f.comments {
				id := int64(c["id"].(int))
				nodes = append(nodes, map[string]any{"isResolved": f.resolved[id], "isOutdated": false,
					"comments": map[string]any{"nodes": []map[string]any{{"databaseId": id}}}})
			}
			write(map[string]any{"data": map[string]any{"repository": map[string]any{"pullRequest": map[string]any{"reviewThreads": map[string]any{"nodes": nodes}}}}})
		default:
			t.Errorf("unexpected forge call %s %s", r.Method, p)
			http.NotFound(w, r)
		}
	})
}

func (f *fakeForge) set(mutate func(*fakeForge)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	mutate(f)
}

// recordingPusher records every branch push.
type recordingPusher struct {
	mu     sync.Mutex
	pushes []string // repository commit branch
	err    error
}

func (p *recordingPusher) PushBranch(_ context.Context, repo, commit, branch string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.err != nil {
		return p.err
	}
	p.pushes = append(p.pushes, repo+" "+commit+" "+branch)
	return nil
}

func (p *recordingPusher) list() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.pushes...)
}

// m37Rig is the engine with the pull request feedback loop wired as the composition root wires it.
type m37Rig struct {
	*m4Rig
	or     *controller.OutboxMessageReconciler
	ap     *controller.ApprovalReconciler
	forge  *fakeForge
	pusher *recordingPusher
	fake   *runtimepkg.Fake
	url    string
	hosts  *source.RepositoryHosts
	clock  *testClock
	reg    *source.Registry
}

func (r *m37Rig) forgeURL(*testing.T) string { return r.url }

// rehost replaces the repositories the repository hosts resolve (the item's remote).
func (r *m37Rig) rehost(_ *testing.T, repos map[string]repository.Repository) {
	r.hosts.Repositories = &repository.MemoryResolver{Repos: repos}
}

const m37Plan = `{"pullRequest":7,"summary":"Fix the loop, decline the rename.","items":[` +
	`{"kind":"thread","id":201,"feedback":"off by one","decision":"address","reason":"valid","change":"use < in main.go"},` +
	`{"kind":"review","id":101,"feedback":"rename the package","decision":"decline","reason":"out of the approved scope"}]}`

// m37Workflow is the feedback loop of factory-plan, compacted: implement → ship → await-feedback → triage → address →
// ship.
func m37Workflow() *factoryv1.Workflow {
	return workflowOf("m37",
		stage("implement", func(s *factoryv1.StageSpec) { s.AgentRef = &factoryv1.LocalRef{Name: "developer"} }),
		stage("ship", func(s *factoryv1.StageSpec) {
			s.Publish = &factoryv1.PublishSpec{Effects: []factoryv1.PublishEffectSpec{{Type: "pullRequest", Draft: true}, {Type: "prFeedbackReplies", ArtifactRef: "feedback-plan"}}}
			s.Gate = &factoryv1.GateSpec{Type: "human-approval", Routes: map[string]factoryv1.GateRoute{"approve": {Next: "await-feedback"}}, OnReject: &factoryv1.GateRoute{Next: "implement"}}
		}),
		stage("await-feedback", func(s *factoryv1.StageSpec) {
			s.Gate = &factoryv1.GateSpec{Type: gate.TypePullRequestFeedback, Routes: map[string]factoryv1.GateRoute{
				"feedback": {Next: "triage"}, "merged": {End: true}, "closed": {Close: true}}}
		}),
		stage("triage", func(s *factoryv1.StageSpec) {
			s.Steps = []factoryv1.StageStepSpec{{Name: "triage", AgentRef: &factoryv1.LocalRef{Name: "reviewer"}, Inputs: []string{"pr-context"}, Outputs: []string{"feedback-plan"}}}
			s.Gate = &factoryv1.GateSpec{Type: "human-approval", Routes: map[string]factoryv1.GateRoute{"approve": {Next: "address"}}, OnReject: &factoryv1.GateRoute{Next: "triage"}}
		}),
		stage("address", func(s *factoryv1.StageSpec) {
			s.Steps = []factoryv1.StageStepSpec{{Name: "address", AgentRef: &factoryv1.LocalRef{Name: "developer"}, Inputs: []string{"feedback-plan"}}}
			s.Gate = &factoryv1.GateSpec{Type: "automated", Routes: map[string]factoryv1.GateRoute{"pass": {Next: "ship"}}}
		}),
	)
}

// twoBundles is a repository whose main branch is exported twice: head1, then head2 (one commit on top).
func twoBundles(t *testing.T) (b1, h1, b2, h2 string) {
	t.Helper()
	src, h1 := sourceRepo(t)
	b1 = filepath.Join(t.TempDir(), "one.bundle")
	gitRun(t, src, "bundle", "create", "-q", b1, "refs/heads/main")
	if err := os.WriteFile(filepath.Join(src, "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, src, "add", "-A")
	gitRun(t, src, "commit", "-q", "-m", "address feedback")
	h2 = trim(gitRun(t, src, "rev-parse", "HEAD"))
	b2 = filepath.Join(t.TempDir(), "two.bundle")
	gitRun(t, src, "bundle", "create", "-q", b2, "refs/heads/main")
	return b1, h1, b2, h2
}

func newM37Rig(t *testing.T, item *factoryv1.WorkItem, repos map[string]repository.Repository, objs ...client.Object) (*m37Rig, string, string) {
	t.Helper()
	forge := newFakeForge()
	srv := httptest.NewServer(forge.handler(t))
	t.Cleanup(srv.Close)
	b1, h1, b2, h2 := twoBundles(t)
	objs = append(objs, m37Workflow(), item, artifactTypeResource(t, "pr-context"), artifactTypeResource(t, "feedback-plan"))
	rig := newM4Rig(t, &checks.FakeExecutor{}, objs...)
	rig.ar.ArtifactTypes = artifactResolver(rig.c)
	fake := runtimepkg.NewFake()
	fake.Done = true
	fake.Result = runtimepkg.RunResult{Status: runtimepkg.RunSucceeded, Outcome: "pass"}
	fake.Exports = map[string]runtimepkg.Export{"item-1-implement-r1": {Path: b1, Ref: "refs/heads/main"}}
	fake.Results = map[string]runtimepkg.RunResult{}
	// Any round (a restart re-runs the triage and the address step under new round numbers).
	for round := 1; round < 40; round++ {
		fake.Exports[fmt.Sprintf("item-1-address-address-r%d", round)] = runtimepkg.Export{Path: b2, Ref: "refs/heads/main"}
		fake.Results[fmt.Sprintf("item-1-triage-triage-r%d", round)] = runtimepkg.RunResult{Status: runtimepkg.RunSucceeded, Outcome: "pass",
			Artifacts: []runtimepkg.Artifact{{Type: "feedback-plan", Format: "json", Content: m37Plan}}}
	}
	rig.ar.Provider = fake

	github := &source.GitHub{BaseURL: srv.URL}
	prs := source.GitHubPullRequests{GitHub: github}
	reg := source.NewRegistry()
	reg.Register("github", github, github)
	reg.RegisterPullRequests("github", github)
	reg.RegisterPullRequestContext("github", prs)
	reg.RegisterPullRequestStatus("github", prs)
	reg.RegisterReviewReplies("github", prs)
	reg.Register("manual", nil, nil)
	sources := &source.MemoryResolver{Sources: map[string]source.Source{
		"github-issues": {Name: "github-issues", Type: "github", Connection: source.Connection{Repo: "acme/app"}},
		"manual":        {Name: "manual", Type: "manual"},
	}}
	if repos == nil {
		repos = map[string]repository.Repository{"repo-a": {Name: "repo-a", DefaultBranch: "aaaa"}}
	}
	hosts := source.NewRepositoryHosts(&repository.MemoryResolver{Repos: repos})
	hosts.Register("github", source.GitHubHost{APIBase: srv.URL})
	rig.ar.Produced.Sources, rig.ar.Produced.PRContexts, rig.ar.Produced.Hosts = sources, reg, hosts

	clock := &testClock{}
	watchers := watch.NewRegistry()
	watchers.Register(gate.TypePullRequestFeedback, &prfeedback.Watcher{Client: rig.c, Sources: sources, Connectors: reg, Hosts: hosts, Repositories: &repository.MemoryResolver{Repos: repos}, Now: clock.Now})
	rig.wi.Outbox = &outbox.StoreOutbox{Client: rig.c}
	rig.wi.Sources = sources
	rig.wi.Watchers = watchers

	pusher := &recordingPusher{}
	handlers := outbox.NewRegistry()
	handlers.Register(&source.PullRequestHandler{Sources: sources, Connectors: reg, Branches: pusher, Hosts: hosts, Items: source.K8sItemRepositories{Client: rig.c}})
	handlers.Register(&source.PRReplyHandler{Sources: sources, Connectors: reg, Hosts: hosts})
	return &m37Rig{m4Rig: rig, forge: forge, pusher: pusher, fake: fake, url: srv.URL, hosts: hosts, clock: clock, reg: reg,
		or: &controller.OutboxMessageReconciler{Client: rig.c, Scheme: rig.c.Scheme(), Handlers: handlers},
		ap: &controller.ApprovalReconciler{Client: rig.c, Scheme: rig.c.Scheme()},
	}, h1, h2
}

func m37Item(sourceRef string) *factoryv1.WorkItem {
	item := itemWithRepos("item-1", "m37", "repo-a")
	item.Spec.SourceRef = factoryv1.LocalRef{Name: sourceRef}
	if sourceRef == "github-issues" {
		item.Spec.ExternalRef = &factoryv1.ExternalRef{ID: "42"}
	}
	return item
}

// drive reconciles every controller until stop holds; approve decides every open gate the human may decide.
func (r *m37Rig) drive(t *testing.T, approve func(stage string) bool, stop func(*factoryv1.WorkItem) bool) *factoryv1.WorkItem {
	t.Helper()
	ctx := context.Background()
	key := func(n string) ctrl.Request {
		return ctrl.Request{NamespacedName: types.NamespacedName{Name: n, Namespace: "default"}}
	}
	for i := 0; i < 120; i++ {
		if _, err := r.wi.Reconcile(ctx, key("item-1")); err != nil {
			t.Fatalf("workitem reconcile: %v", err)
		}
		for _, ws := range listWorkspaces(t, r.c) {
			if _, err := r.ws.Reconcile(ctx, key(ws.Name)); err != nil {
				t.Fatalf("workspace reconcile: %v", err)
			}
		}
		for _, run := range listAgentRuns(t, r.c) {
			if _, err := r.ar.Reconcile(ctx, key(run.Name)); err != nil {
				t.Fatalf("agentrun reconcile: %v", err)
			}
		}
		for _, m := range listOutboxMessages(t, r.c) {
			if _, err := r.or.Reconcile(ctx, key(m.Name)); err != nil {
				t.Fatalf("outbox reconcile: %v", err)
			}
		}
		for _, a := range listApprovals(t, r.c) {
			if a.Spec.Decision == "" && approve != nil && approve(a.Spec.Stage) {
				a.Spec.Decision = "approve"
				if err := r.c.Update(ctx, &a); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := r.ap.Reconcile(ctx, key(a.Name)); err != nil {
				t.Fatal(err)
			}
		}
		if got := getItem(t, r.c, "item-1"); stop(got) {
			return got
		}
	}
	got := getItem(t, r.c, "item-1")
	t.Fatalf("did not converge: stage=%q phase=%q message=%q", got.Status.Stage, got.Status.Phase, got.Status.Message)
	return nil
}

func awaiting(i *factoryv1.WorkItem) bool {
	return i.Status.Stage == "await-feedback" && i.Status.Phase == "Waiting" && strings.HasPrefix(i.Status.Message, "awaiting review feedback")
}

func approveShip(stage string) bool { return stage == "ship" }
func approveAll(string) bool        { return true }

// noise is the feedback that never starts a round: the factory's own marked review, a bot's review, a resolved human
// thread and a human's approval.
func noise(f *fakeForge) {
	f.reviews = []map[string]any{
		{"id": 11, "user": map[string]string{"login": "factory", "type": "User"}, "state": "CHANGES_REQUESTED", "body": "verdict\n\n" + reviewmarker.Format("item-1", "x")},
		{"id": 12, "user": map[string]string{"login": "lint-bot", "type": "Bot"}, "state": "CHANGES_REQUESTED", "body": "style"},
		{"id": 13, "user": map[string]string{"login": "bob", "type": "User"}, "state": "APPROVED", "body": "lgtm"},
	}
	f.comments = []map[string]any{{"id": 21, "user": map[string]string{"login": "carol", "type": "User"}, "path": "a.go", "line": 1, "position": 1, "body": "done already"}}
	f.resolved[21] = true
}

// humanFeedback adds a human review requesting changes (101) and an unresolved human thread (201).
func humanFeedback(f *fakeForge) {
	noise(f)
	f.reviews = append(f.reviews, map[string]any{"id": 101, "user": map[string]string{"login": "alice", "type": "User"}, "state": "CHANGES_REQUESTED", "body": "rename the package"})
	f.comments = append(f.comments, map[string]any{"id": 201, "user": map[string]string{"login": "alice", "type": "User"}, "path": "main.go", "line": 3, "position": 2, "body": "off by one"})
}

func runsOfStage(t *testing.T, c client.Client, stage string) []factoryv1.AgentRun {
	var out []factoryv1.AgentRun
	for _, r := range listAgentRuns(t, c) {
		if r.Spec.Stage == stage {
			out = append(out, r)
		}
	}
	return out
}

// AC-M37-1: the first publish pushes the candidate to the item's branch and opens one pull request; the item records
// status.pullRequest {number, url, branch, head} and waits on it.
func TestAC_M37_1_ThePullRequestIsRecordedOnTheItem(t *testing.T) {
	rig, h1, _ := newM37Rig(t, m37Item("github-issues"), nil)
	got := rig.drive(t, approveShip, awaiting)
	pr := got.Status.PullRequest
	if pr == nil || pr.Number != 7 || pr.URL != "https://github.example/acme/app/pull/7" || pr.Branch != "factory/item-1" || pr.Head != h1 || pr.State != "open" {
		t.Fatalf("pullRequest = %+v, want #7 on factory/item-1 at %s", pr, h1)
	}
	if rig.forge.opened != 1 {
		t.Fatalf("pull requests opened = %d, want 1", rig.forge.opened)
	}
	if p := rig.pusher.list(); len(p) != 1 || p[0] != "repo-a "+h1+" factory/item-1" {
		t.Fatalf("pushes = %v", p)
	}
}

// AC-M37-2 / AC-M37-3 / AC-M37-4 / AC-M37-5 / AC-M37-6 share one feedback round.
func feedbackRound(t *testing.T) (*m37Rig, string, string) {
	rig, h1, h2 := newM37Rig(t, m37Item("github-issues"), nil)
	rig.forge.set(noise)
	rig.drive(t, approveShip, awaiting)
	// Noise only: re-observing starts no round.
	for i := 0; i < 3; i++ {
		rig.drive(t, approveShip, awaiting)
	}
	if n := len(runsOfStage(t, rig.c, "triage")); n != 0 {
		t.Fatalf("triage runs = %d on noise only, want 0", n)
	}
	rig.forge.set(humanFeedback)
	return rig, h1, h2
}

// AC-M37-3: a human's changes-requested review or unresolved thread starts exactly one feedback round; the factory's
// own review, a bot's review and a resolved thread start none, and re-observing the same feedback starts no second.
func TestAC_M37_3_NewFeedbackStartsExactlyOneRound(t *testing.T) {
	rig, _, _ := feedbackRound(t)
	got := rig.drive(t, nil, func(i *factoryv1.WorkItem) bool {
		return i.Status.Stage == "triage" && i.Status.Phase == "AwaitingApproval"
	})
	if pr := got.Status.PullRequest; pr.SeenReviewID != 101 || pr.SeenCommentID != 201 {
		t.Fatalf("seen marks = %d/%d, want 101/201", pr.SeenReviewID, pr.SeenCommentID)
	}
	for i := 0; i < 5; i++ {
		rig.drive(t, nil, func(*factoryv1.WorkItem) bool { return true })
	}
	if n := len(runsOfStage(t, rig.c, "triage")); n != 1 {
		t.Fatalf("triage runs = %d, want exactly 1", n)
	}
}

// AC-M37-4: the triage step receives the item's own pull request context (with thread and review ids), publishes a
// schema-valid feedback-plan, and the item waits at a human gate; a plan that addresses without a change is refused.
func TestAC_M37_4_TriagePublishesAFeedbackPlanAndWaitsForAHuman(t *testing.T) {
	rig, _, _ := feedbackRound(t)
	got := rig.drive(t, nil, func(i *factoryv1.WorkItem) bool {
		return i.Status.Stage == "triage" && i.Status.Phase == "AwaitingApproval"
	})
	spec, ok := rig.fake.Spec("default", "item-1", "item-1-triage-triage-r4")
	if !ok {
		t.Fatal("triage run not started")
	}
	var ctxIn source.PRContext
	for _, in := range spec.Inputs {
		if in.Type == "pr-context" {
			_ = json.Unmarshal([]byte(in.Content), &ctxIn)
		}
	}
	ids := map[int64]bool{}
	for _, r := range ctxIn.Reviews {
		ids[r.ID] = true
	}
	for _, th := range ctxIn.ReviewThreads {
		ids[th.ID] = true
	}
	if !ids[101] || !ids[201] {
		t.Fatalf("pr-context of PR #7 lacks the feedback ids: %+v", ctxIn)
	}
	var plans int
	for _, a := range listArtifacts(t, rig.c) {
		if a.Spec.ArtifactTypeRef.Name == "feedback-plan" {
			plans++
		}
	}
	if plans != 1 || got.Status.Phase != "AwaitingApproval" {
		t.Fatalf("feedback-plans = %d, phase %q", plans, got.Status.Phase)
	}
	at, err := artifactResolver(rig.c).Resolve(context.Background(), "feedback-plan")
	if err != nil || at.Schema == nil {
		t.Fatalf("feedback-plan type: %v", err)
	}
	if err := at.Schema.ValidateJSON(m37Plan); err != nil {
		t.Fatalf("the plan is not schema-valid: %v", err)
	}
	bad := `{"pullRequest":7,"summary":"s","items":[{"kind":"thread","id":201,"feedback":"f","decision":"address","reason":"r"}]}`
	if err := at.Schema.ValidateJSON(bad); err == nil {
		t.Fatal("an address entry without a change must be refused")
	}
}

// AC-M37-2 / AC-M37-5: after approval the change is implemented from the pull request's head and the re-publish pushes
// the new candidate to the same branch without opening a second pull request.
func TestAC_M37_5_TheChangeStartsFromThePRHeadAndUpdatesTheSamePR(t *testing.T) {
	rig, h1, h2 := feedbackRound(t)
	got := rig.drive(t, approveAll, func(i *factoryv1.WorkItem) bool { return i.Status.Round > 4 && awaiting(i) })
	spec, ok := rig.fake.Spec("default", "item-1", "item-1-address-address-r5")
	if !ok || len(spec.Seeds) == 0 || spec.Seeds[0].Commit != h1 {
		t.Fatalf("address run seeds = %+v, want the PR head %s", spec.Seeds, h1)
	}
	if rig.forge.opened != 1 {
		t.Fatalf("pull requests opened = %d, want still 1", rig.forge.opened)
	}
	p := rig.pusher.list()
	if len(p) != 2 || p[1] != "repo-a "+h2+" factory/item-1" {
		t.Fatalf("pushes = %v, want the new candidate on the same branch", p)
	}
	if got.Status.PullRequest.Head != h2 || got.Status.PullRequest.Number != 7 {
		t.Fatalf("pullRequest = %+v", got.Status.PullRequest)
	}
}

// TestAC_M37_2_RePublishUpdatesTheSamePullRequest is AC-M37-2's own proof (shared with AC-M37-5).
func TestAC_M37_2_RePublishUpdatesTheSamePullRequest(t *testing.T) {
	TestAC_M37_5_TheChangeStartsFromThePRHeadAndUpdatesTheSamePR(t)
}

// AC-M37-6: every triaged entry gets exactly one reply through the outbox — the thread in its thread (with the commit),
// the declined review as a comment (with the reason) — and later publishes reply to none again.
func TestAC_M37_6_EachTriagedEntryIsAnsweredExactlyOnce(t *testing.T) {
	rig, _, h2 := feedbackRound(t)
	rig.drive(t, approveAll, func(i *factoryv1.WorkItem) bool { return i.Status.Round > 4 && awaiting(i) })
	for i := 0; i < 3; i++ {
		rig.drive(t, approveAll, awaiting)
	}
	if n := rig.forge.replies["/repos/acme/app/pulls/7/comments/201/replies"]; n != 1 {
		t.Fatalf("thread replies = %d, want 1", n)
	}
	if n := rig.forge.comment["/repos/acme/app/issues/7/comments"]; n != 1 {
		t.Fatalf("review replies = %d, want 1", n)
	}
	joined := strings.Join(rig.forge.lastReply, "\n")
	if !strings.Contains(joined, "Addressed in "+h2) || !strings.Contains(joined, "out of the approved scope") {
		t.Fatalf("replies = %q", joined)
	}
	var replies int
	for _, m := range listOutboxMessages(t, rig.c) {
		if m.Spec.Action == "publish-pr-reply" {
			replies++
		}
	}
	if replies != 2 {
		t.Fatalf("reply messages = %d, want 2", replies)
	}
}

// AC-M37-7: a merged pull request ends the item Done; one closed unmerged ends it Closed.
func TestAC_M37_7_MergedIsDoneClosedIsClosed(t *testing.T) {
	for _, tc := range []struct{ state, phase string }{{"merged", "Done"}, {"closed", "Closed"}} {
		rig, _, _ := newM37Rig(t, m37Item("github-issues"), nil)
		rig.drive(t, approveShip, awaiting)
		rig.forge.set(func(f *fakeForge) { f.state = tc.state })
		got := rig.drive(t, approveShip, func(i *factoryv1.WorkItem) bool { return string(i.Status.Phase) == tc.phase })
		if got.Status.PullRequest.State != tc.state {
			t.Fatalf("%s: state = %q", tc.state, got.Status.PullRequest.State)
		}
	}
}

// AC-M37-9: the authored factory-plan routes ship → await-feedback → triage-feedback → address-feedback →
// feedback-review → feedback-verify → ship, and the PR's merge ends it, a close closes it.
func TestAC_M37_9_FactoryPlanDeclaresTheFeedbackLoop(t *testing.T) {
	compiled, err := workflow.Compile(workflowFromFile(t, "factory-plan.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	route := func(stage, outcome string) string { n, _ := compiled.Route(stage, outcome); return n }
	if route("ship", "approve") != "await-feedback" || route("await-feedback", "feedback") != "triage-feedback" ||
		route("triage-feedback", "approve") != "address-feedback" || route("address-feedback", "pass") != "feedback-review" ||
		route("feedback-review", "approve") != "feedback-verify" || route("feedback-verify", "pass") != "ship" {
		t.Fatal("factory-plan does not declare the feedback loop")
	}
	if _, end := compiled.Route("await-feedback", "merged"); !end || !compiled.Closes("await-feedback", "closed") {
		t.Fatal("merged must end the item and closed must close it")
	}
	ship, _ := compiled.Get("ship")
	if len(ship.Publish.Effects) != 2 || ship.Publish.Effects[1].Type != "prFeedbackReplies" {
		t.Fatalf("ship publish = %+v", ship.Publish)
	}
}

// AC-M37-10: a manual item (its source cannot open pull requests) opens its pull request on its repository's own
// remote, authenticated by the repository's git secretRef, and records it.
func TestAC_M37_10_AManualItemOpensItsPROnTheRepositoryRemote(t *testing.T) {
	rig, h1, _ := newM37Rig(t, m37Item("manual"), nil)
	// The repository's remote is on the fake GitHub's host.
	host := strings.TrimPrefix(rig.forgeURL(t), "http://")
	repos := map[string]repository.Repository{"repo-a": {Name: "repo-a", DefaultBranch: "aaaa", GitURL: "https://" + host + "/acme/app.git"}}
	rig.rehost(t, repos)
	got := rig.drive(t, approveShip, awaiting)
	if pr := got.Status.PullRequest; pr == nil || pr.Number != 7 || pr.Head != h1 {
		t.Fatalf("pullRequest = %+v", pr)
	}
	if rig.forge.opened != 1 {
		t.Fatalf("opened = %d", rig.forge.opened)
	}
}

// AC-M37-11: an error that can never succeed (no pull request target, a 4xx) fails the publication at once, and the
// item is Blocked naming the publication and the reason — never Done.
func TestAC_M37_11_APermanentErrorFailsAtOnceAndBlocksTheItem(t *testing.T) {
	for _, tc := range []struct {
		name   string
		source string
		status int
		reason string
	}{{"no target", "manual", 0, "can open pull requests"}, {"422", "github-issues", http.StatusUnprocessableEntity, "HTTP 422"}} {
		rig, _, _ := newM37Rig(t, m37Item(tc.source), nil)
		rig.forge.set(func(f *fakeForge) { f.openFail = tc.status })
		got := rig.drive(t, approveShip, func(i *factoryv1.WorkItem) bool { return i.Status.Phase == "Blocked" })
		if !strings.Contains(got.Status.Message, "publication item-1-ship-pullrequest-0-publish-r2 (publish-pr) failed") || !strings.Contains(got.Status.Message, tc.reason) {
			t.Fatalf("%s: message = %q", tc.name, got.Status.Message)
		}
		m := getOutboxMessage(t, rig.c, "item-1-ship-pullrequest-0-publish-r2")
		if m.Status.Phase != factoryv1.OutboxFailed || m.Status.Attempts != 1 {
			t.Fatalf("%s: message %s after %d attempt(s), want Failed after 1", tc.name, m.Status.Phase, m.Status.Attempts)
		}
	}
}

// AC-M37-12: a transient error keeps retrying with backoff, and the item is not Done while its publication is pending.
func TestAC_M37_12_ATransientErrorRetriesAndTheItemIsNotDone(t *testing.T) {
	rig, _, _ := newM37Rig(t, m37Item("github-issues"), nil)
	rig.forge.set(func(f *fakeForge) { f.openFail = http.StatusBadGateway })
	ship := workflowOf("m37", stage("implement", func(s *factoryv1.StageSpec) { s.AgentRef = &factoryv1.LocalRef{Name: "developer"} }),
		stage("ship", func(s *factoryv1.StageSpec) {
			s.Publish = &factoryv1.PublishSpec{Effects: []factoryv1.PublishEffectSpec{{Type: "pullRequest"}}}
		}))
	var wf factoryv1.Workflow
	if err := rig.c.Get(context.Background(), types.NamespacedName{Name: "m37", Namespace: "default"}, &wf); err != nil {
		t.Fatal(err)
	}
	wf.Spec = ship.Spec
	if err := rig.c.Update(context.Background(), &wf); err != nil {
		t.Fatal(err)
	}
	got := rig.drive(t, nil, func(i *factoryv1.WorkItem) bool {
		return i.Status.Stage == "ship" && i.Status.Phase == "Waiting"
	})
	if !strings.HasPrefix(got.Status.Message, "waiting for publication") {
		t.Fatalf("message = %q", got.Status.Message)
	}
	m := getOutboxMessage(t, rig.c, "item-1-ship-pullrequest-0-publish-r2")
	if m.Status.Phase != factoryv1.OutboxPending || m.Status.NextAttemptAt == nil || m.Status.LastError == "" {
		t.Fatalf("message = %+v, want Pending with a backoff", m.Status)
	}
	// The forge recovers; once the publication is delivered the item finishes.
	rig.forge.set(func(f *fakeForge) { f.openFail = 0 })
	m.Status.NextAttemptAt = &metav1.Time{}
	if err := rig.c.Status().Update(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	if got := rig.drive(t, nil, reached("Done")); got.Status.Phase != "Done" {
		t.Fatalf("phase = %q", got.Status.Phase)
	}
}

// AC-M37-13: a publish message enqueued before it carried the repository and branch (an old payload) is still
// delivered: the handler takes them from the owning item.
func TestAC_M37_13_AnOldPublishPayloadIsDelivered(t *testing.T) {
	rig, h1, _ := newM37Rig(t, m37Item("manual"), nil)
	host := strings.TrimPrefix(rig.forgeURL(t), "http://")
	rig.rehost(t, map[string]repository.Repository{"repo-a": {Name: "repo-a", GitURL: "https://" + host + "/acme/app.git"}})
	item := getItem(t, rig.c, "item-1")
	ctl := true
	old := &factoryv1.OutboxMessage{ObjectMeta: metav1.ObjectMeta{Name: "item-1-ship-pullrequest-0-publish-r53", Namespace: "default",
		OwnerReferences: []metav1.OwnerReference{{APIVersion: factoryv1.GroupVersion.String(), Kind: "WorkItem", Name: "item-1", UID: item.UID, Controller: &ctl}}},
		Spec: factoryv1.OutboxMessageSpec{SourceRef: &factoryv1.LocalRef{Name: "manual"}, ExternalID: "item-1", Action: "publish-pr",
			Payload: runtime.RawExtension{Raw: []byte(`{"head":"` + h1 + `","draft":true,"title":"t","body":"b"}`)}}}
	if err := rig.c.Create(context.Background(), old); err != nil {
		t.Fatal(err)
	}
	if _, err := rig.or.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: old.Name, Namespace: "default"}}); err != nil {
		t.Fatal(err)
	}
	if m := getOutboxMessage(t, rig.c, old.Name); m.Status.Phase != factoryv1.OutboxDelivered {
		t.Fatalf("old message = %s: %s", m.Status.Phase, m.Status.LastError)
	}
	if p := rig.pusher.list(); len(p) != 1 || p[0] != "repo-a "+h1+" factory/item-1" {
		t.Fatalf("pushes = %v", p)
	}
}

// AC-M37-14: opening the pull request is idempotent: when a lost earlier delivery already opened it (or GitHub answers
// "A pull request already exists"), the publish finds and records it instead of opening a second or blocking.
func TestAC_M37_14_OpeningThePullRequestIsIdempotent(t *testing.T) {
	rig, h1, _ := newM37Rig(t, m37Item("github-issues"), nil)
	rig.forge.set(func(f *fakeForge) { f.existing = true })
	got := rig.drive(t, approveShip, awaiting)
	if pr := got.Status.PullRequest; pr == nil || pr.Number != 7 || pr.Head != h1 || rig.forge.openCalls != 0 {
		t.Fatalf("existing PR: pullRequest = %+v, open calls = %d, want #7 recorded without opening", pr, rig.forge.openCalls)
	}

	rig, _, _ = newM37Rig(t, m37Item("github-issues"), nil)
	rig.forge.set(func(f *fakeForge) {
		f.openFail = http.StatusUnprocessableEntity
		f.openBody = `{"message":"Validation Failed","errors":[{"message":"A pull request already exists for acme:factory/item-1."}]}`
	})
	got = rig.drive(t, approveShip, awaiting)
	if pr := got.Status.PullRequest; pr == nil || pr.Number != 7 {
		t.Fatalf("already exists: pullRequest = %+v, want #7 found and recorded", pr)
	}
}

// AC-M37-15: after a restart the fresh round answers the triaged entries again (a restart nonce in the reply key), and
// within one round each entry is still answered exactly once.
func TestAC_M37_15_ARestartedRoundRepliesAgainOncePerEntry(t *testing.T) {
	rig, _, _ := feedbackRound(t)
	rig.drive(t, approveAll, func(i *factoryv1.WorkItem) bool { return i.Status.Round > 4 && awaiting(i) })
	item := getItem(t, rig.c, "item-1")
	item.Spec.Restart = &factoryv1.RestartRequest{ID: "again-1", Stage: "triage"}
	if err := rig.c.Update(context.Background(), item); err != nil {
		t.Fatal(err)
	}
	rig.drive(t, approveAll, func(i *factoryv1.WorkItem) bool { return i.Status.RestartHandled == "again-1" && awaiting(i) })
	for i := 0; i < 3; i++ {
		rig.drive(t, approveAll, awaiting)
	}
	if n := rig.forge.replies["/repos/acme/app/pulls/7/comments/201/replies"]; n != 2 {
		t.Fatalf("thread replies = %d, want 2 (once per round)", n)
	}
	if n := rig.forge.comment["/repos/acme/app/issues/7/comments"]; n != 2 {
		t.Fatalf("review replies = %d, want 2 (once per round)", n)
	}
}

// AC-M37-17: a branch someone else moved is a permanent error naming the diverged branch, and the item is Blocked
// with it (the factory never force-pushes).
func TestAC_M37_17_ADivergedBranchBlocksTheItem(t *testing.T) {
	rig, _, _ := newM37Rig(t, m37Item("github-issues"), nil)
	rig.pusher.err = outbox.Permanent(errors.New("the PR branch factory/item-1 has diverged from the factory's candidate"))
	got := rig.drive(t, approveShip, func(i *factoryv1.WorkItem) bool { return i.Status.Phase == "Blocked" })
	if !strings.Contains(got.Status.Message, "has diverged") {
		t.Fatalf("message = %q", got.Status.Message)
	}
}

// AC-M37-18: a 401 or a 422 on the head of a just-pushed branch is retried (bounded by the outbox's attempt cap), not
// failed at once; other 4xx stay permanent (AC-M37-11).
func TestAC_M37_18_TransientForgeRejectionsAreRetried(t *testing.T) {
	for _, tc := range []struct {
		status int
		body   string
	}{{http.StatusUnauthorized, `{"message":"Bad credentials"}`}, {http.StatusUnprocessableEntity, `{"message":"Validation Failed","errors":[{"resource":"PullRequest","field":"head","code":"invalid"}]}`}} {
		rig, _, _ := newM37Rig(t, m37Item("github-issues"), nil)
		rig.forge.set(func(f *fakeForge) { f.openFail, f.openBody = tc.status, tc.body })
		rig.drive(t, approveShip, func(i *factoryv1.WorkItem) bool { return i.Status.Stage == "await-feedback" })
		m := getOutboxMessage(t, rig.c, "item-1-ship-pullrequest-0-publish-r2")
		if m.Status.Phase != factoryv1.OutboxPending || m.Status.NextAttemptAt == nil {
			t.Fatalf("HTTP %d: message = %s, want Pending with a backoff", tc.status, m.Status.Phase)
		}
	}
}

// AC-M37-19: a waiting watch gate does not rewrite an unchanged status, and a forge error it reports is redacted.
func TestAC_M37_19_TheWatchIsQuietAndRedacted(t *testing.T) {
	rig, _, _ := newM37Rig(t, m37Item("github-issues"), nil)
	got := rig.drive(t, approveShip, awaiting)
	rv := got.ResourceVersion
	for i := 0; i < 3; i++ {
		got = rig.drive(t, approveShip, awaiting)
	}
	if got.ResourceVersion != rv {
		t.Fatalf("resourceVersion %s → %s: an unchanged wait rewrote the status", rv, got.ResourceVersion)
	}
	rig.forge.set(func(f *fakeForge) { f.statusErr = "upstream failed for token ghp_abcdefghijklmnopqrstuvwxyz0123" })
	got = rig.drive(t, approveShip, func(i *factoryv1.WorkItem) bool { return strings.HasPrefix(i.Status.Message, "watching:") })
	if strings.Contains(got.Status.Message, "ghp_abcdefghijklmnopqrstuvwxyz0123") {
		t.Fatalf("message leaks the token: %q", got.Status.Message)
	}
}

// AC-M37-20: a repository git url carrying credentials (userinfo) is refused; the token is referenced by git.secretRef.
func TestAC_M37_20_AGitURLWithCredentialsIsRefused(t *testing.T) {
	for _, bad := range []string{"https://x:tok@github.com/acme/app.git", "https://tok@github.com/acme/app.git", "git:pw@github.com:acme/app.git"} {
		if err := workspace.ValidateURL(bad); err == nil || !strings.Contains(err.Error(), "secretRef") {
			t.Errorf("%s: %v, want refused", bad, err)
		}
	}
	if err := workspace.ValidateURL("git@github.com:acme/app.git"); err != nil {
		t.Errorf("an ssh user name is allowed: %v", err)
	}
}
