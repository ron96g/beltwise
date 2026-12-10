// Acceptance tests for P2 — a pull request review follows up on the author's answers, bounded (ADR-0172). A fake
// GitHub HTTP server holds the reviewed pull request #7 (its reviews, inline threads, reactions and comparisons); the
// real engine, run, outbox and approval controllers run workflows/pr-review.yaml over the fake client with a fake data
// plane, the review-follow-up watcher, the review-delta producer and the publish-time validator wired as the
// composition root wires them. Registry: acceptance/criteria.yaml.
package acceptance

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/agent"
	"github.com/ron96g/beltwise/controlplane/internal/checks"
	"github.com/ron96g/beltwise/controlplane/internal/controller"
	"github.com/ron96g/beltwise/controlplane/internal/gate"
	"github.com/ron96g/beltwise/controlplane/internal/outbox"
	"github.com/ron96g/beltwise/controlplane/internal/reviewdelta"
	"github.com/ron96g/beltwise/controlplane/internal/reviewfollowup"
	"github.com/ron96g/beltwise/controlplane/internal/reviewmarker"
	runtimepkg "github.com/ron96g/beltwise/controlplane/internal/runtime"
	"github.com/ron96g/beltwise/controlplane/internal/source"
	"github.com/ron96g/beltwise/controlplane/internal/tools"
	"github.com/ron96g/beltwise/controlplane/internal/watch"
	"github.com/ron96g/beltwise/controlplane/internal/workflow"
)

// p2Forge is a GitHub serving pull request #7 of acme/app, reviewed by the factory (token user factory-bot).
type p2Forge struct {
	mu        sync.Mutex
	state     string
	head      string
	nextID    int64
	reviews   []map[string]any
	comments  []map[string]any
	resolved  map[int64]bool
	outdated  map[int64]bool
	reactions []string // "<comment id>:<content>"
	refuse    bool     // refuse every reaction (422)
	compare   map[string][]map[string]any
	now       func() time.Time
}

func newP2Forge(now func() time.Time) *p2Forge {
	return &p2Forge{state: "open", head: "rev1", nextID: 501, resolved: map[int64]bool{}, outdated: map[int64]bool{},
		compare: map[string][]map[string]any{}, now: now}
}

func (f *p2Forge) id() int64 { f.nextID++; return f.nextID - 1 }

func (f *p2Forge) comment(id, reviewID, replyTo int64, login, kind, path string, line int, body string) map[string]any {
	c := map[string]any{"id": id, "pull_request_review_id": reviewID, "user": map[string]string{"login": login, "type": kind},
		"path": path, "line": line, "position": 1, "body": body, "created_at": f.now().UTC().Format(time.RFC3339),
		"html_url": fmt.Sprintf("https://github.example/acme/app/pull/7#discussion_r%d", id)}
	if replyTo != 0 {
		c["in_reply_to_id"] = replyTo
	}
	return c
}

// reply adds a reply by login (a User, or a Bot when bot) to the thread rooted at root and returns its id.
func (f *p2Forge) reply(root int64, login string, bot bool, body string) int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	kind := map[bool]string{true: "Bot", false: "User"}[bot]
	id := f.id()
	f.comments = append(f.comments, f.comment(id, f.id(), root, login, kind, "main.go", 0, body))
	return id
}

// thread adds a thread rooted by a human (not the factory's) and returns its root id.
func (f *p2Forge) thread(login, body string) int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	id := f.id()
	f.comments = append(f.comments, f.comment(id, f.id(), 0, login, "User", "main.go", 1, body))
	return id
}

// factoryThread adds an inline finding of the factory's review 500 and returns its id.
func (f *p2Forge) factoryThread(line int) int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	id := f.id()
	f.comments = append(f.comments, f.comment(id, 500, 0, "factory-bot", "User", "main.go", line, "finding"))
	return id
}

func (f *p2Forge) set(fn func(*p2Forge)) { f.mu.Lock(); fn(f); f.mu.Unlock() }

func (f *p2Forge) snapshot() (reactions []string, comments []map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.reactions), slices.Clone(f.comments)
}

func (f *p2Forge) handler(t *testing.T) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		write := func(v any) { _ = json.NewEncoder(w).Encode(v) }
		page := func(v []map[string]any) {
			if r.URL.Query().Get("page") == "1" || r.URL.Query().Get("page") == "" {
				write(v)
				return
			}
			write([]any{})
		}
		p := r.URL.Path
		switch {
		case p == "/user":
			http.Error(w, `{"message":"Resource not accessible by integration"}`, http.StatusForbidden)
		case r.Method == http.MethodGet && p == "/repos/acme/app/pulls/7":
			write(map[string]any{"number": 7, "state": map[bool]string{true: "closed", false: "open"}[f.state != "open"], "merged": f.state == "merged",
				"html_url": "https://github.example/acme/app/pull/7", "user": map[string]string{"login": "alice"},
				"head": map[string]string{"sha": f.head, "ref": "feature"}})
		case r.Method == http.MethodGet && p == "/repos/acme/app/pulls/7/files":
			if r.URL.Query().Get("page") != "1" {
				write([]any{})
				return
			}
			write([]map[string]any{{"filename": "main.go", "patch": "@@ -1,3 +1,4 @@\n a\n b\n+c\n d"}})
		case r.Method == http.MethodGet && p == "/repos/acme/app/pulls/7/reviews":
			page(f.reviews)
		case r.Method == http.MethodPost && p == "/repos/acme/app/pulls/7/reviews":
			var body struct {
				Body     string `json:"body"`
				Event    string `json:"event"`
				Comments []struct {
					Path string `json:"path"`
					Line int    `json:"line"`
					Body string `json:"body"`
				} `json:"comments"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			rid := f.id()
			f.reviews = append(f.reviews, map[string]any{"id": rid, "user": map[string]string{"login": "factory-bot", "type": "User"},
				"state": map[string]string{"COMMENT": "COMMENTED", "APPROVE": "APPROVED", "REQUEST_CHANGES": "CHANGES_REQUESTED"}[body.Event],
				"body":  body.Body, "submitted_at": f.now().UTC().Format(time.RFC3339)})
			for _, c := range body.Comments {
				f.comments = append(f.comments, f.comment(f.id(), rid, 0, "factory-bot", "User", c.Path, c.Line, c.Body))
			}
			write(map[string]any{"id": rid})
		case r.Method == http.MethodGet && p == "/repos/acme/app/pulls/7/comments":
			page(f.comments)
		case r.Method == http.MethodPost && strings.HasPrefix(p, "/repos/acme/app/pulls/7/comments/") && strings.HasSuffix(p, "/replies"):
			root, _ := strconv.ParseInt(strings.TrimSuffix(strings.TrimPrefix(p, "/repos/acme/app/pulls/7/comments/"), "/replies"), 10, 64)
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			id := f.id()
			f.comments = append(f.comments, f.comment(id, f.id(), root, "factory-bot", "User", "main.go", 0, body["body"]))
			write(map[string]any{"id": id})
		case r.Method == http.MethodPost && strings.HasPrefix(p, "/repos/acme/app/pulls/comments/") && strings.HasSuffix(p, "/reactions"):
			if f.refuse {
				http.Error(w, `{"message":"Validation Failed","errors":["reactions are disabled"]}`, http.StatusUnprocessableEntity)
				return
			}
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			id := strings.TrimSuffix(strings.TrimPrefix(p, "/repos/acme/app/pulls/comments/"), "/reactions")
			f.reactions = append(f.reactions, id+":"+body["content"])
			write(map[string]any{"id": 1, "content": body["content"]})
		case r.Method == http.MethodGet && strings.HasPrefix(p, "/repos/acme/app/compare/"):
			write(map[string]any{"files": f.compare[strings.TrimPrefix(p, "/repos/acme/app/compare/")]})
		case p == "/repos/acme/app/issues/7/comments":
			write([]any{})
		case strings.HasSuffix(p, "/check-runs"):
			write(map[string]any{"check_runs": []any{}})
		case strings.HasSuffix(p, "/status"):
			write(map[string]any{"statuses": []any{}})
		case p == "/graphql":
			var nodes []map[string]any
			for _, c := range f.comments {
				if _, reply := c["in_reply_to_id"]; reply {
					continue
				}
				id := c["id"].(int64)
				ids := []map[string]any{{"databaseId": id}}
				for _, o := range f.comments {
					if o["in_reply_to_id"] == id {
						ids = append(ids, map[string]any{"databaseId": o["id"]})
					}
				}
				nodes = append(nodes, map[string]any{"isResolved": f.resolved[id], "isOutdated": f.outdated[id], "comments": map[string]any{"nodes": ids}})
			}
			write(map[string]any{"data": map[string]any{"repository": map[string]any{"pullRequest": map[string]any{"reviewThreads": map[string]any{"nodes": nodes}}}}})
		default:
			t.Errorf("unexpected forge call %s %s (the factory never resolves a thread)", r.Method, p)
			http.NotFound(w, r)
		}
	})
}

// p2InitialReport is the first review: three inline findings on the changed lines 2–4 of main.go (threads 502–504).
const p2InitialReport = `{"verdict":"partially-accepted","summary":"Adds a counter to main.go and prints it.",` +
	`"rationale":"The change is sound but three lines need work.","accepted":["The structure is fine."],` +
	`"requiredChanges":["Fix the three lines."],"findings":[` +
	`{"severity":"blocking","path":"main.go","line":2,"message":"b is off by one."},` +
	`{"severity":"blocking","path":"main.go","line":3,"message":"c needs a test."},` +
	`{"severity":"non-blocking","path":"main.go","line":4,"message":"d could be shorter."}]}`

func p2FollowUp(threads string, findings string) string {
	return `{"round":"follow-up","verdict":"partially-accepted","summary":"The author answered two threads and pushed a fix.",` +
		`"rationale":"One point is still open after the replies.","accepted":["The fix for c."],"requiredChanges":["Fix b."],` +
		`"threads":[` + threads + `],"findings":[` + findings + `]}`
}

type p2Rig struct {
	*m4Rig
	forge *p2Forge
	fake  *runtimepkg.Fake
	clock *testClock
	or    *controller.OutboxMessageReconciler
	ap    *controller.ApprovalReconciler
	reg   *source.Registry
	srcs  *source.MemoryResolver
	url   string
}

func p2Workflow(t *testing.T, mutate func(*factoryv1.Workflow)) *factoryv1.Workflow {
	wf := workflowFromFile(t, "pr-review.yaml")
	if mutate != nil {
		mutate(wf)
	}
	return wf
}

func newP2Rig(t *testing.T, wf *factoryv1.Workflow) *p2Rig {
	t.Helper()
	clock := &testClock{}
	clock.set(t0)
	forge := newP2Forge(clock.Now)
	srv := httptest.NewServer(forge.handler(t))
	t.Cleanup(srv.Close)
	item := itemWithRepos("item-1", "pr-review", "repo-a")
	item.Spec.Revision = "rev1"
	item.Spec.SourceRef = factoryv1.LocalRef{Name: "prs"}
	item.Spec.ExternalRef = &factoryv1.ExternalRef{ID: "7"}
	rig := newM4Rig(t, &checks.FakeExecutor{}, withReviewAgents(wf, item,
		stepAgent("code-researcher", "researcher system prompt", "coding"), stepAgent("reviewer", "reviewer system prompt", "coding"),
		artifactTypeResource(t, "signal"), artifactTypeResource(t, "research-notes"), artifactTypeResource(t, "pr-explanation"),
		artifactTypeResource(t, "pr-review-report"), artifactTypeResource(t, "pr-context"), artifactTypeResource(t, "review-delta"))...)
	rig.ar.ArtifactTypes = artifactResolver(rig.c)
	rig.ar.Agents = &agent.K8sResolver{Client: rig.c, Namespace: "default"}
	fake := runtimepkg.NewFake()
	fake.Done = true
	fake.Result = runtimepkg.RunResult{Status: runtimepkg.RunSucceeded, Outcome: "pass"}
	fake.Results = map[string]runtimepkg.RunResult{
		"item-1-analyze-research-change-r1": {Status: runtimepkg.RunSucceeded, Outcome: "pass",
			Artifacts: []runtimepkg.Artifact{{Type: "research-notes", Format: "markdown", Content: "# Research\n"}}},
		"item-1-analyze-explain-change-r1": {Status: runtimepkg.RunSucceeded, Outcome: "pass",
			Artifacts: []runtimepkg.Artifact{{Type: "pr-explanation", Format: "markdown", Content: "# Change\n"}}},
		"item-1-analyze-review-change-r1": {Status: runtimepkg.RunSucceeded, Outcome: "partially-accepted",
			Artifacts: []runtimepkg.Artifact{{Type: "pr-review-report", Format: "json", Content: p2InitialReport}}},
	}
	rig.ar.Provider = fake

	github := &source.GitHub{BaseURL: srv.URL}
	prs := source.GitHubPullRequests{GitHub: github}
	reg := source.NewRegistry()
	reg.Register("github-pr", prs, prs)
	reg.RegisterReviews("github-pr", prs)
	reg.RegisterPullRequestContext("github-pr", prs)
	reg.RegisterPullRequestStatus("github-pr", prs)
	reg.RegisterReviewReplies("github-pr", prs)
	reg.RegisterThreadAcknowledger("github-pr", prs)
	reg.RegisterRevisionComparer("github-pr", prs)
	srcs := &source.MemoryResolver{Sources: map[string]source.Source{"prs": {Name: "prs", Type: "github-pr", Connection: source.Connection{Repo: "acme/app"}}}}
	rig.ar.Produced.Sources, rig.ar.Produced.PRContexts, rig.ar.Produced.Comparers = srcs, reg, reg

	watchers := watch.NewRegistry()
	watchers.Register(gate.TypeReviewFollowUp, &reviewfollowup.Watcher{Client: rig.c, Sources: srcs, Connectors: reg, Now: clock.Now})
	rig.wi.Outbox = &outbox.StoreOutbox{Client: rig.c}
	rig.wi.Sources = srcs
	rig.wi.Watchers = watchers
	handlers := outbox.NewRegistry()
	handlers.Register(&source.ReviewHandler{Sources: srcs, Connectors: reg})
	handlers.Register(&source.ReviewThreadHandler{Sources: srcs, Connectors: reg})
	return &p2Rig{m4Rig: rig, forge: forge, fake: fake, clock: clock, reg: reg, srcs: srcs, url: srv.URL,
		or: &controller.OutboxMessageReconciler{Client: rig.c, Scheme: rig.c.Scheme(), Handlers: handlers},
		ap: &controller.ApprovalReconciler{Client: rig.c, Scheme: rig.c.Scheme()}}
}

// drive reconciles every controller until stop holds; approve decides the open gates the human approves.
func (r *p2Rig) drive(t *testing.T, approve func(stage string) bool, stop func(*factoryv1.WorkItem) bool) *factoryv1.WorkItem {
	t.Helper()
	ctx := context.Background()
	key := func(n string) ctrl.Request {
		return ctrl.Request{NamespacedName: types.NamespacedName{Name: n, Namespace: "default"}}
	}
	for i := 0; i < 150; i++ {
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

func approveAllP2(string) bool { return true }

func awaitingReplies(i *factoryv1.WorkItem) bool {
	return i.Status.Stage == "await-replies" && i.Status.Phase == "Waiting" && strings.HasPrefix(i.Status.Message, "awaiting replies")
}

func atFollowUpGate(i *factoryv1.WorkItem) bool {
	return i.Status.Stage == "follow-up-review" && i.Status.Phase == "AwaitingApproval"
}

// reviewed drives the first review to the posted state: the item waits for replies at await-replies.
func (r *p2Rig) reviewed(t *testing.T) {
	t.Helper()
	r.drive(t, approveAllP2, awaitingReplies)
}

// answer sets the follow-up run's report for every round.
func (r *p2Rig) answer(report string) {
	for round := 1; round < 60; round++ {
		r.fake.Results[fmt.Sprintf("item-1-follow-up-review-answer-threads-r%d", round)] = runtimepkg.RunResult{Status: runtimepkg.RunSucceeded,
			Outcome: "partially-accepted", Artifacts: []runtimepkg.Artifact{{Type: "pr-review-report", Format: "json", Content: report}}}
	}
}

func (r *p2Rig) followUpRounds(t *testing.T) int {
	rounds := map[string]bool{}
	for _, run := range runsOfStage(t, r.c, "follow-up-review") {
		rounds[run.Labels[factoryv1.RunRoundLabel]] = true
	}
	return len(rounds)
}

func (r *p2Rig) outboxActions(t *testing.T) []string {
	var out []string
	for _, m := range listOutboxMessages(t, r.c) {
		out = append(out, m.Spec.Action)
	}
	slices.Sort(out)
	return out
}

// AC-P2-1: per thread the factory computes factoryComments and awaitingFactory from the forge's comments.
func TestAC_P2_1_PRContextCountsTheFactorysThreads(t *testing.T) {
	clock := &testClock{}
	clock.set(t0)
	forge := newP2Forge(clock.Now)
	srv := httptest.NewServer(forge.handler(t))
	t.Cleanup(srv.Close)
	forge.set(func(f *p2Forge) {
		// The factory's review 500 with four inline threads: 501, 502, 503, 504.
		f.reviews = append(f.reviews, map[string]any{"id": int64(500), "user": map[string]string{"login": "factory-bot", "type": "User"},
			"state": "CHANGES_REQUESTED", "body": "verdict\n\n" + reviewmarker.Format("item-1", "rev1")})
		f.nextID = 501
		for line := 1; line <= 4; line++ {
			f.comments = append(f.comments, f.comment(f.id(), 500, 0, "factory-bot", "User", "main.go", line, "finding"))
		}
	})
	r1 := forge.reply(501, "alice", false, "fixed it")
	forge.reply(501, "factory-bot", false, "Still off by one.\n\n"+reviewmarker.FormatReply("item-1", "rev2", reviewmarker.KindFollowUp))
	r3 := forge.reply(501, "alice", false, "now really fixed")
	forge.reply(502, "factory-bot", false, "Addressed in rev2.\n\n"+reviewmarker.FormatReply("item-1", "rev2", reviewmarker.KindAddressed))
	forge.reply(503, "lint-bot", true, "style")
	forge.reply(504, "alice", false, "resolved anyway")
	forge.set(func(f *p2Forge) { f.resolved[504] = true })
	human := forge.thread("alice", "my own note")
	forge.reply(human, "bob", false, "agreed")
	outdated := forge.factoryThread(2)
	forge.set(func(f *p2Forge) { f.outdated[outdated] = true })
	forge.reply(outdated, "alice", false, "moved")

	prs := source.GitHubPullRequests{GitHub: &source.GitHub{BaseURL: srv.URL}}
	snap, err := prs.PullRequestContext(context.Background(), source.Source{Name: "prs", Type: "github-pr", Connection: source.Connection{Repo: "acme/app"}}, "7", "")
	if err != nil {
		t.Fatal(err)
	}
	snap.Attribute("item-1")
	snap.AwaitReplies(r1)
	by := map[string]source.PRThread{}
	for _, th := range snap.ReviewThreads {
		by[th.ThreadID] = th
	}
	id := func(n int64) string { return strconv.FormatInt(n, 10) }
	check := func(thread string, factory, comments int, awaiting, ack bool) {
		t.Helper()
		th := by[thread]
		if th.FactoryThread() != (factory == 1) || th.FactoryComments != comments || th.AwaitingFactory != awaiting || th.Acknowledged != ack {
			t.Fatalf("thread %s: factory=%v comments=%d awaiting=%v ack=%v; want %d %d %v %v", thread, th.FactoryThread(), th.FactoryComments, th.AwaitingFactory, th.Acknowledged, factory, comments, awaiting, ack)
		}
	}
	check("501", 1, 2, true, false)         // finding + follow-up; a newer human reply awaits
	check("502", 1, 1, false, true)         // the acknowledgement does not use the budget
	check("503", 1, 1, false, false)        // a bot's reply never awaits
	check("504", 1, 1, false, false)        // resolved
	check(id(human), 0, 0, false, false)    // a human's own thread is not the factory's
	check(id(outdated), 1, 1, false, false) // outdated
	snap.AwaitReplies(r3)                   // the round's mark covers the reply: nothing new
	for _, th := range snap.ReviewThreads {
		if th.AwaitingFactory {
			t.Fatalf("thread %s awaits after the mark %d", th.ThreadID, r3)
		}
	}
	// The artifact type declares the fields.
	at := artifactTypeResource(t, "pr-context")
	for _, f := range []string{"factoryComments", "awaitingFactory"} {
		if !strings.Contains(string(at.Spec.Schema.JSONSchema.Raw), f) {
			t.Fatalf("pr-context schema lacks %s", f)
		}
	}
}

// AC-P2-2: after the review is posted, a human reply in a factory thread starts exactly one round after the settle
// window; noise starts none.
func TestAC_P2_2_AHumanReplyStartsExactlyOneRound(t *testing.T) {
	rig := newP2Rig(t, p2Workflow(t, nil))
	rig.reviewed(t)
	_, comments := rig.forge.snapshot()
	if len(comments) != 3 {
		t.Fatalf("posted inline findings = %d, want 3", len(comments))
	}
	// Noise: a bot reply, a human's own thread with a reply, a reply in a resolved and in an outdated factory thread,
	// and the factory's own marked reply.
	rig.forge.reply(502, "lint-bot", true, "style")
	own := rig.forge.thread("bob", "my question")
	rig.forge.reply(own, "alice", false, "answer")
	rig.forge.reply(503, "alice", false, "resolved")
	rig.forge.reply(504, "alice", false, "moved")
	rig.forge.reply(502, "factory-bot", false, "x\n\n"+reviewmarker.FormatReply("item-1", "rev1", reviewmarker.KindFollowUp))
	rig.forge.set(func(f *p2Forge) { f.resolved[503] = true; f.outdated[504] = true })
	got := rig.drive(t, nil, func(i *factoryv1.WorkItem) bool { return true })
	for i := 0; i < 3; i++ {
		got = rig.drive(t, nil, func(i *factoryv1.WorkItem) bool { return true })
	}
	if !awaitingReplies(got) || rig.followUpRounds(t) != 0 {
		t.Fatalf("noise started a round: %q / %q", got.Status.Stage, got.Status.Message)
	}

	rig.answer(p2FollowUp(`{"threadId":"502","verdict":"addressed"}`, ``))
	rig.forge.reply(502, "alice", false, "fixed in my head")
	got = rig.drive(t, nil, func(i *factoryv1.WorkItem) bool {
		return strings.Contains(i.Status.Message, "waiting") && strings.Contains(i.Status.Message, "author to finish")
	})
	if got.Status.Stage != "await-replies" {
		t.Fatalf("the settle window did not hold the round: %q", got.Status.Stage)
	}
	rig.clock.set(t0.Add(3 * time.Minute))
	rig.drive(t, nil, atFollowUpGate)
	if n := rig.followUpRounds(t); n != 1 {
		t.Fatalf("rounds = %d, want 1", n)
	}
	// Approved and published, the item is back at the watch with the reply taken: no second round.
	rig.drive(t, approveAllP2, awaitingReplies)
	for i := 0; i < 3; i++ {
		rig.drive(t, approveAllP2, func(*factoryv1.WorkItem) bool { return true })
	}
	if n := rig.followUpRounds(t); n != 1 {
		t.Fatalf("rounds = %d after the round, want 1", n)
	}
}

// AC-P2-3: new commits alone start a round that re-pins the review; merged → Done, closed → Closed.
func TestAC_P2_3_NewCommitsRePinTheReviewMergedAndClosedEndIt(t *testing.T) {
	rig := newP2Rig(t, p2Workflow(t, nil))
	rig.reviewed(t)
	rig.answer(p2FollowUp(`{"threadId":"503","verdict":"addressed"}`, ``))
	rig.forge.set(func(f *p2Forge) { f.head = "rev2" })
	got := rig.drive(t, nil, atFollowUpGate)
	if got.Spec.Revision != "rev2" || got.Status.ReviewFollowUp == nil || got.Status.ReviewFollowUp.ReviewedRevision != "rev1" {
		t.Fatalf("revision = %q, follow-up = %+v; want re-pinned at rev2 from rev1", got.Spec.Revision, got.Status.ReviewFollowUp)
	}
	for _, ws := range listWorkspaces(t, rig.c) {
		if ws.Spec.BaseRef != "rev2" {
			t.Fatalf("workspace %s baseRef = %q, want rev2 (re-prepared)", ws.Name, ws.Spec.BaseRef)
		}
	}
	rig.drive(t, approveAllP2, awaitingReplies)
	rig.forge.set(func(f *p2Forge) { f.state = "merged" })
	if got := rig.drive(t, nil, reached("Done")); !strings.Contains(got.Status.Message, "merged") {
		t.Fatalf("message = %q", got.Status.Message)
	}

	closed := newP2Rig(t, p2Workflow(t, nil))
	closed.reviewed(t)
	closed.forge.set(func(f *p2Forge) { f.state = "closed" })
	closed.drive(t, nil, reached("Closed"))
}

// AC-P2-4: the rounds are bounded (default 5); then the item ends Done naming the open threads.
func TestAC_P2_4_RoundsAreBoundedAndEndDone(t *testing.T) {
	rig := newP2Rig(t, p2Workflow(t, nil))
	rig.reviewed(t)
	rig.answer(p2FollowUp(``, ``))
	for n := 2; n <= 6; n++ {
		rig.forge.set(func(f *p2Forge) { f.head = fmt.Sprintf("rev%d", n) })
		rig.drive(t, approveAllP2, func(i *factoryv1.WorkItem) bool {
			return i.Spec.Revision == fmt.Sprintf("rev%d", n) && awaitingReplies(i)
		})
	}
	if n := rig.followUpRounds(t); n != reviewfollowup.DefaultMaxRounds {
		t.Fatalf("rounds = %d, want %d", n, reviewfollowup.DefaultMaxRounds)
	}
	rig.forge.set(func(f *p2Forge) { f.head = "rev7"; f.resolved[503] = true })
	got := rig.drive(t, approveAllP2, func(i *factoryv1.WorkItem) bool {
		return i.Status.Phase == "Done" || i.Status.Phase == "Blocked" || i.Status.Phase == "Failed"
	})
	if got.Status.Phase != "Done" || !strings.Contains(got.Status.Message, "used up") ||
		!strings.Contains(got.Status.Message, "main.go:2") || strings.Contains(got.Status.Message, "main.go:3") {
		t.Fatalf("phase %q message %q, want Done naming the open threads (not the resolved one)", got.Status.Phase, got.Status.Message)
	}
	if rig.followUpRounds(t) != reviewfollowup.DefaultMaxRounds || got.Spec.Revision != "rev6" {
		t.Fatalf("a round past the bound started")
	}
}

// AC-P2-5: a follow-up round gets a produced review-delta from the last reviewed revision to the pinned head.
func TestAC_P2_5_TheRoundGetsTheReviewDelta(t *testing.T) {
	rig := newP2Rig(t, p2Workflow(t, nil))
	rig.reviewed(t)
	rig.answer(p2FollowUp(``, ``))
	rig.forge.set(func(f *p2Forge) {
		f.head = "rev2"
		f.compare["rev1...rev2"] = []map[string]any{{"filename": "main.go", "patch": "@@ -1,4 +1,6 @@\n a\n b\n+c2\n+c3\n c\n d"}}
	})
	got := rig.drive(t, nil, atFollowUpGate)
	var d reviewdelta.Delta
	readArtifact(t, rig, fmt.Sprintf("item-1-review-delta-r%d", got.Status.Round), &d)
	if !d.NewCommits || d.From != "rev1" || d.To != "rev2" || len(d.Files) != 1 || d.Files[0].Path != "main.go" ||
		len(d.Files[0].Changed) != 1 || d.Files[0].Changed[0] != [2]int{3, 4} {
		t.Fatalf("delta = %+v", d)
	}
	// A reply-only round: no new commits, no files.
	rig.drive(t, approveAllP2, awaitingReplies)
	rig.forge.reply(502, "alice", false, "why?")
	rig.clock.set(t0.Add(time.Hour))
	got = rig.drive(t, nil, atFollowUpGate)
	readArtifact(t, rig, fmt.Sprintf("item-1-review-delta-r%d", got.Status.Round), &d)
	if d.NewCommits || len(d.Files) != 0 || d.From != "rev2" || d.To != "rev2" {
		t.Fatalf("reply-only delta = %+v", d)
	}
}

func readArtifact(t *testing.T, rig *p2Rig, name string, out any) {
	t.Helper()
	var a factoryv1.Artifact
	if err := rig.c.Get(context.Background(), types.NamespacedName{Namespace: "default", Name: name}, &a); err != nil {
		t.Fatalf("artifact %s: %v", name, err)
	}
	if err := json.Unmarshal([]byte(a.Spec.Content), out); err != nil {
		t.Fatal(err)
	}
}

// p2Publisher is publish_artifact with the follow-up validator, over a follow-up run of round 3 whose pr-context and
// review-delta the factory recorded.
func p2Publisher(t *testing.T, newCommits bool, followUpRun bool) (tools.Tool, client.Client) {
	t.Helper()
	item := itemOf("item-1", "pr-review")
	item.Status.Round = 3
	run := &factoryv1.AgentRun{ObjectMeta: metav1.ObjectMeta{Name: "run-1", Namespace: "default", Labels: map[string]string{factoryv1.RunRoundLabel: "3"}},
		Spec: factoryv1.AgentRunSpec{WorkItemRef: factoryv1.LocalRef{Name: "item-1"}, Stage: "follow-up-review", Outputs: []string{"pr-review-report"},
			Inputs: []string{"pr-context", "pr-review-report"}}}
	if followUpRun {
		run.Spec.Inputs = append(run.Spec.Inputs, "review-delta")
	}
	thread := func(id string, comments []source.PRComment, resolved bool) source.PRThread {
		return source.PRThread{ThreadID: id, Path: "main.go", Line: 2, Resolved: resolved, Comments: comments}
	}
	factory := source.PRComment{ID: 1, AuthorKind: source.AuthorFactory, Body: "finding"}
	human := source.PRComment{ID: 9, AuthorKind: source.AuthorHuman, Body: "reply"}
	snap := source.PRContext{ReviewThreads: []source.PRThread{
		thread("10", []source.PRComment{factory, human}, false),                                            // awaiting, budget left
		thread("11", []source.PRComment{factory, {ID: 2, AuthorKind: source.AuthorFactory}, human}, false), // awaiting, budget used
		thread("12", []source.PRComment{factory}, false),                                                   // no reply
		thread("13", []source.PRComment{{ID: 3, AuthorKind: source.AuthorHuman}, human}, false),            // not the factory's
	}}
	for i := range snap.ReviewThreads {
		th := &snap.ReviewThreads[i]
		for _, c := range th.Comments {
			if c.AuthorKind == source.AuthorFactory {
				th.FactoryComments++
			}
		}
		_, replied := th.LatestHumanReply()
		th.AwaitingFactory = th.FactoryThread() && replied
	}
	delta := reviewdelta.Build("rev1", "rev1", nil, false)
	if newCommits {
		delta = reviewdelta.Build("rev1", "rev2", []source.FileDiff{{Path: "main.go", Patch: "@@ -1,2 +1,3 @@\n a\n+b\n c"}}, false)
	}
	produced := func(typ string, v any) *factoryv1.Artifact {
		b, _ := json.Marshal(v)
		return &factoryv1.Artifact{ObjectMeta: metav1.ObjectMeta{Name: "item-1-" + typ + "-r3", Namespace: "default"},
			Spec: factoryv1.ArtifactSpec{WorkItemRef: factoryv1.LocalRef{Name: "item-1"}, Stage: "follow-up-review",
				ArtifactTypeRef: factoryv1.LocalRef{Name: typ}, Content: string(b)}}
	}
	c := testClient(t, testScheme(t), artifactTypeResource(t, "pr-review-report"), item, run,
		produced(source.PRContextType, snap), produced(reviewdelta.Type, delta))
	pub := &tools.ArtifactPublisher{Client: c, Types: artifactResolver(c), Namespace: "default",
		Validators: map[string]tools.ArtifactValidator{reviewfollowup.ReportType: &reviewfollowup.Validator{Client: c}}}
	return pub.Tool(), c
}

func publishReport(t *testing.T, tool tools.Tool, report string) map[string]any {
	t.Helper()
	args, _ := json.Marshal(map[string]string{"artifactType": "pr-review-report", "content": report})
	out, err := tool(context.Background(), "run-1", args)
	if err != nil {
		t.Fatalf("publish: %v", err)
	}
	b, _ := json.Marshal(out)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	return m
}

func refused(t *testing.T, tool tools.Tool, report, want string) {
	t.Helper()
	got := publishReport(t, tool, report)
	text, _ := json.Marshal(got)
	if got["accepted"] != false || !strings.Contains(string(text), want) {
		t.Fatalf("publish = %s, want a refusal naming %q", text, want)
	}
}

// AC-P2-6: publish_artifact enforces the round's bounds from the factory's own records.
func TestAC_P2_6_PublishRefusesAnUnboundedRound(t *testing.T) {
	tool, _ := p2Publisher(t, true, true)
	ok := `{"threadId":"10","verdict":"follow-up","body":"Please add the test."},{"threadId":"11","verdict":"hand-over"}`
	refused(t, tool, p2FollowUp(`{"threadId":"10","verdict":"addressed"}`, ``), "thread 11 (main.go) has a new reply and no verdict")
	refused(t, tool, p2FollowUp(ok+`,{"threadId":"13","verdict":"addressed"}`, ``), "thread 13 is not a thread the factory opened")
	refused(t, tool, p2FollowUp(ok+`,{"threadId":"12","verdict":"hand-over"}`, ``), "thread 12 has no new reply to answer")
	refused(t, tool, p2FollowUp(`{"threadId":"10","verdict":"addressed"},{"threadId":"11","verdict":"follow-up","body":"Once more, please."}`, ``),
		"thread 11 already has the factory's follow-up")
	refused(t, tool, p2FollowUp(ok, `{"severity":"blocking","path":"main.go","line":3,"message":"not a changed line"}`), "findings[0]: main.go:3 is not a line the new commits changed")
	refused(t, tool, p2FollowUp(ok, `{"severity":"blocking","message":"a general finding"}`), "raises no general finding")
	refused(t, tool, strings.Replace(p2FollowUp(``, ``), `"round":"follow-up"`, `"round":"initial"`, 1), `set \"round\": \"follow-up\"`)

	noCommits, _ := p2Publisher(t, false, true)
	refused(t, noCommits, p2FollowUp(ok, `{"severity":"blocking","path":"main.go","line":2,"message":"new code"}`), "no new commits since the last review")

	// A conforming round: every awaiting thread answered, a thread addressed by the commits, a finding on new code.
	got := publishReport(t, tool, p2FollowUp(ok+`,{"threadId":"12","verdict":"addressed"}`,
		`{"severity":"blocking","path":"main.go","line":2,"message":"b is new and wrong"}`))
	if got["accepted"] != true {
		t.Fatalf("a conforming round was refused: %v", got)
	}
	// The first review of a pull request gives no thread verdicts.
	initial, _ := p2Publisher(t, false, false)
	refused(t, initial, p2FollowUp(ok, ``), `set \"round\": \"initial\"`)
}

// AC-P2-7: pr-review-report v5 declares round and threads with the body rules, and only the neutral sides.
func TestAC_P2_7_ReportSchemaV5(t *testing.T) {
	at := artifactTypeResource(t, "pr-review-report")
	// v6 (ADR-0170) adds raisedBy/dropped on top of v5's round and threads.
	if at.Spec.Schema.Version != "6" {
		t.Fatalf("version = %q, want 6", at.Spec.Schema.Version)
	}
	tool, _ := p2Publisher(t, true, false)
	base := strings.Replace(p2InitialReport, `"verdict"`, `"round":"initial","verdict"`, 1)
	if got := publishReport(t, tool, base); got["accepted"] != true {
		t.Fatalf("an initial v5 report was refused: %v", got)
	}
	for name, report := range map[string]string{
		"RIGHT side":             strings.Replace(p2InitialReport, `"line":2,`, `"line":2,"side":"RIGHT",`, 1),
		"threads in an initial":  strings.Replace(p2InitialReport, `"verdict"`, `"threads":[{"threadId":"1","verdict":"addressed"}],"verdict"`, 1),
		"follow-up without body": strings.Replace(p2InitialReport, `"verdict"`, `"round":"follow-up","threads":[{"threadId":"1","verdict":"follow-up"}],"verdict"`, 1),
		"addressed with a body":  strings.Replace(p2InitialReport, `"verdict"`, `"round":"follow-up","threads":[{"threadId":"1","verdict":"addressed","body":"thanks a lot"}],"verdict"`, 1),
	} {
		tool, _ := p2Publisher(t, true, false)
		if got := publishReport(t, tool, report); got["accepted"] != false || got["violations"] == nil {
			t.Fatalf("%s: publish = %v, want a schema violation", name, got)
		}
	}
}

// AC-P2-8: an approved round's verdicts are carried out exactly once each; no review without new findings.
func TestAC_P2_8_ARoundIsPublishedOncePerThread(t *testing.T) {
	rig := newP2Rig(t, p2Workflow(t, nil))
	rig.reviewed(t)
	// Round 1 (replies only): the author answered 502; the factory says it is addressed — a reaction, no review.
	a1 := rig.forge.reply(502, "alice", false, "fixed b")
	rig.answer(p2FollowUp(`{"threadId":"502","verdict":"addressed"}`, ``))
	rig.clock.set(t0.Add(time.Hour))
	rig.drive(t, nil, atFollowUpGate)
	if acts := rig.outboxActions(t); slices.Contains(acts, "publish-review-thread") {
		t.Fatalf("a thread verdict was enqueued before the human approved: %v", acts)
	}
	rig.drive(t, approveAllP2, awaitingReplies)
	reactions, _ := rig.forge.snapshot()
	if !slices.Equal(reactions, []string{fmt.Sprint(a1) + ":+1"}) {
		t.Fatalf("reactions = %v, want +1 on the author's reply %d", reactions, a1)
	}
	if acts := rig.outboxActions(t); slices.Index(acts, "publish-pr-review") < 0 || countOf(acts, "publish-pr-review") != 1 {
		t.Fatalf("actions = %v, want only the first review posted", acts)
	}

	// Round 2 (replies and new commits): follow-up on 503, hand over 502, 504 addressed by the commits, a new finding.
	rig.forge.reply(503, "alice", false, "c is tested elsewhere")
	a3 := rig.forge.reply(502, "alice", false, "please look again")
	rig.forge.set(func(f *p2Forge) {
		f.head = "rev2"
		f.compare["rev1...rev2"] = []map[string]any{{"filename": "main.go", "patch": "@@ -1,4 +1,5 @@\n a\n b\n+c\n+e\n d"}}
	})
	rig.answer(p2FollowUp(`{"threadId":"503","verdict":"follow-up","body":"Please link the test."},{"threadId":"502","verdict":"hand-over"},{"threadId":"504","verdict":"addressed"}`,
		`{"severity":"non-blocking","path":"main.go","line":4,"message":"e is new and unused"}`))
	rig.clock.set(t0.Add(2 * time.Hour))
	rig.drive(t, approveAllP2, func(i *factoryv1.WorkItem) bool { return i.Spec.Revision == "rev2" && awaitingReplies(i) })
	reactions, comments := rig.forge.snapshot()
	want := []string{fmt.Sprint(a1) + ":+1", fmt.Sprint(a3) + ":eyes", "504:+1"}
	if !slices.Equal(reactions, want) {
		t.Fatalf("reactions = %v, want %v", reactions, want)
	}
	var followUps, acks int
	for _, c := range comments {
		body, _ := c["body"].(string)
		m, ok := reviewmarker.Parse(body)
		switch {
		case ok && m.Kind == reviewmarker.KindFollowUp && c["in_reply_to_id"] == int64(503) && strings.HasPrefix(body, "Please link the test."):
			followUps++
		case ok && m.Kind == reviewmarker.KindAddressed && c["in_reply_to_id"] == int64(504) && strings.HasPrefix(body, "Addressed in rev2."):
			acks++
		}
	}
	if followUps != 1 || acks != 1 {
		t.Fatalf("follow-up replies = %d, addressed replies = %d; want 1 each", followUps, acks)
	}
	if n := countOf(rig.outboxActions(t), "publish-pr-review"); n != 2 {
		t.Fatalf("reviews = %d, want 2 (the round with a new finding posts one)", n)
	}
	// A redelivery of the follow-up posts nothing new: the budget the factory counts says it is there.
	var msg factoryv1.OutboxMessage
	for _, m := range listOutboxMessages(t, rig.c) {
		var p struct{ ThreadID, Verdict string }
		_ = json.Unmarshal(m.Spec.Payload.Raw, &p)
		if m.Spec.Action == "publish-review-thread" && p.ThreadID == "503" {
			msg = m
		}
	}
	h := &source.ReviewThreadHandler{Sources: rig.srcs, Connectors: rig.reg}
	if _, err := h.Deliver(context.Background(), outbox.Delivery{SourceRef: "prs", ExternalID: "7", Payload: msg.Spec.Payload.Raw}); err != nil {
		t.Fatal(err)
	}
	if _, after := rig.forge.snapshot(); len(after) != len(comments) {
		t.Fatalf("a redelivered follow-up posted again")
	}
}

func countOf(xs []string, x string) int {
	n := 0
	for _, v := range xs {
		if v == x {
			n++
		}
	}
	return n
}

// AC-P2-9: the acknowledger is a neutral, per-forge port; a refused reaction or a forge without one is permanent and
// blocks the item.
func TestAC_P2_9_ARefusedReactionBlocksTheItem(t *testing.T) {
	rig := newP2Rig(t, p2Workflow(t, nil))
	rig.reviewed(t)
	rig.forge.reply(502, "alice", false, "fixed")
	rig.forge.set(func(f *p2Forge) { f.refuse = true })
	rig.answer(p2FollowUp(`{"threadId":"502","verdict":"addressed"}`, ``))
	rig.clock.set(t0.Add(time.Hour))
	got := rig.drive(t, approveAllP2, reached("Blocked"))
	if !strings.Contains(got.Status.Message, "reactions are disabled") {
		t.Fatalf("message = %q, want the forge's reason", got.Status.Message)
	}

	noAcks := source.NewRegistry()
	noAcks.Register("github-pr", nil, nil)
	noAcks.RegisterPullRequestContext("github-pr", source.GitHubPullRequests{GitHub: &source.GitHub{BaseURL: rig.url}})
	h := &source.ReviewThreadHandler{Sources: rig.srcs, Connectors: noAcks}
	if _, err := h.Deliver(context.Background(), outbox.Delivery{SourceRef: "prs", ExternalID: "7", Payload: json.RawMessage(`{"item":"item-1","threadId":"502","verdict":"addressed"}`)}); err == nil || !outbox.IsPermanent(err) {
		t.Fatalf("a forge without an acknowledger: %v, want a permanent error", err)
	}
	if _, ok := noAcks.ThreadAcknowledger("github-pr"); ok {
		t.Fatal("an acknowledger was registered")
	}
	// The vocabulary is neutral: the port takes forge.Ack* kinds; GitHub's spellings stay in the connector.
	if _, err := (source.GitHubPullRequests{GitHub: &source.GitHub{BaseURL: "http://127.0.0.1:1"}}).Acknowledge(context.Background(),
		source.Source{Connection: source.Connection{Repo: "acme/app"}}, "7", source.ThreadComment{ThreadID: "1", CommentID: "1"}, "+1"); err == nil || !outbox.IsPermanent(err) {
		t.Fatalf("a forge spelling was accepted: %v", err)
	}
}

// AC-P2-10: workflows/pr-review.yaml declares the follow-up phase and compiles.
func TestAC_P2_10_PrReviewDeclaresTheFollowUpPhase(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(definitionsRoot, "workflows", "pr-review.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var wf factoryv1.Workflow
	if err := yaml.UnmarshalStrict(data, &wf); err != nil {
		t.Fatal(err)
	}
	if len(wf.Spec.Phases) != 2 || wf.Spec.Phases[1].Name != "follow-up" {
		t.Fatalf("phases = %+v", wf.Spec.Phases)
	}
	st := map[string]factoryv1.StageSpec{}
	for _, s := range wf.Spec.Phases[1].Stages {
		st[s.Name] = s
	}
	await, review, pub := st["await-replies"], st["follow-up-review"], st["publish-follow-up"]
	if await.Gate == nil || await.Gate.Type != gate.TypeReviewFollowUp || await.Gate.SettleSeconds == nil ||
		await.Gate.Routes["replies"].Next != "follow-up-review" || !await.Gate.Routes["merged"].End || !await.Gate.Routes["closed"].Close ||
		!await.Gate.Routes[reviewfollowup.OutcomeExhausted].End {
		t.Fatalf("await-replies = %+v", await.Gate)
	}
	if len(review.Steps) != 1 || review.Steps[0].Name != "answer-threads" || len(review.Steps[0].SkillRefs) != 1 ||
		review.Steps[0].SkillRefs[0].Name != "pull-request-follow-up" || !slices.Contains(review.Steps[0].Inputs, "review-delta") ||
		review.Gate == nil || review.Gate.Type != "human-approval" || review.Gate.Routes["approve"].Next != "publish-follow-up" {
		t.Fatalf("follow-up-review = %+v", review)
	}
	if pub.Publish == nil || pub.Publish.Effects[0].Type != "prReview" || pub.Publish.Effects[0].ReviewStage != "follow-up-review" ||
		pub.Gate == nil || pub.Gate.Routes["pass"].Next != "await-replies" {
		t.Fatalf("publish-follow-up = %+v", pub)
	}
	if _, err := workflow.Compile(&wf); err != nil {
		t.Fatalf("compile: %v", err)
	}
	if _, err := os.Stat(filepath.Join(definitionsRoot, "skills", "pull-request-follow-up.md")); err != nil {
		t.Fatal(err)
	}
}

// stubWatcher reports a fixed outcome: the pr-review tests that end at the first review stand in for the forge.
type stubWatcher struct{ outcome string }

func (w stubWatcher) Observe(context.Context, *factoryv1.WorkItem, *factoryv1.GateSpec) (watch.Observation, error) {
	return watch.Observation{Outcome: w.outcome, Message: "stub: " + w.outcome}, nil
}

// followUpStub is a watcher registry whose review-follow-up gate reports outcome ("" waits).
func followUpStub(outcome string) *watch.Registry {
	r := watch.NewRegistry()
	r.Register(gate.TypeReviewFollowUp, stubWatcher{outcome})
	return r
}

// failingStatus fails the engine's next status write of the item entering the follow-up stage, once.
type failingStatus struct {
	client.Client
	mu   sync.Mutex
	left int
}

func (f *failingStatus) Status() client.SubResourceWriter {
	return &failingWriter{SubResourceWriter: f.Client.Status(), f: f}
}

type failingWriter struct {
	client.SubResourceWriter
	f *failingStatus
}

func (w *failingWriter) Update(ctx context.Context, obj client.Object, opts ...client.SubResourceUpdateOption) error {
	w.f.mu.Lock()
	if wi, ok := obj.(*factoryv1.WorkItem); ok && wi.Status.Stage == "follow-up-review" && w.f.left > 0 {
		w.f.left--
		w.f.mu.Unlock()
		return fmt.Errorf("injected: the API server refused the status write")
	}
	w.f.mu.Unlock()
	return w.SubResourceWriter.Update(ctx, obj, opts...)
}

// AC-P2-12: a failed status write after the re-pin resumes the same round: exactly one round, its delta from the
// revision reviewed before.
func TestAC_P2_12_AFailedWriteAfterTheRePinResumesTheRound(t *testing.T) {
	rig := newP2Rig(t, p2Workflow(t, nil))
	rig.reviewed(t)
	rig.answer(p2FollowUp(``, ``))
	rig.forge.set(func(f *p2Forge) {
		f.head = "rev2"
		f.compare["rev1...rev2"] = []map[string]any{{"filename": "main.go", "patch": "@@ -1,2 +1,3 @@\n a\n+b\n c"}}
	})
	failing := &failingStatus{Client: rig.c, left: 1}
	rig.wi.Client = failing
	key := ctrl.Request{NamespacedName: types.NamespacedName{Name: "item-1", Namespace: "default"}}
	if _, err := rig.wi.Reconcile(context.Background(), key); err == nil {
		t.Fatal("the injected status write did not fail")
	}
	mid := getItem(t, rig.c, "item-1")
	if mid.Spec.Revision != "rev2" || mid.Status.Stage != "await-replies" || mid.Status.ReviewFollowUp == nil ||
		mid.Status.ReviewFollowUp.PendingHead != "rev2" || mid.Status.ReviewFollowUp.ReviewedRevision != "rev1" {
		t.Fatalf("after the failed write: revision %q stage %q follow-up %+v; want re-pinned with the round recorded", mid.Spec.Revision, mid.Status.Stage, mid.Status.ReviewFollowUp)
	}
	got := rig.drive(t, nil, atFollowUpGate)
	if n := rig.followUpRounds(t); n != 1 || got.Status.ReviewFollowUp.PendingHead != "" {
		t.Fatalf("rounds = %d, follow-up = %+v; want exactly one entered round", n, got.Status.ReviewFollowUp)
	}
	var d reviewdelta.Delta
	readArtifact(t, rig, fmt.Sprintf("item-1-review-delta-r%d", got.Status.Round), &d)
	if d.From != "rev1" || d.To != "rev2" || !d.NewCommits {
		t.Fatalf("delta = %+v, want rev1..rev2", d)
	}
	rig.drive(t, approveAllP2, awaitingReplies)
	if n := rig.followUpRounds(t); n != 1 {
		t.Fatalf("rounds = %d after the round, want 1", n)
	}
}
