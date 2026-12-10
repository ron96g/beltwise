// Acceptance tests for C23 — the result stays visible; a review on your own pull request still posts (ADR-0165).
// The connector criteria run the real GitHub connector against a fake GitHub server; the end-to-end criterion drives
// workflows/pr-review.yaml through a failed publication and a restart from publish-review.
// Registry: acceptance/criteria.yaml (ADR-0100).
package acceptance

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/agent"
	"github.com/ron96g/beltwise/controlplane/internal/controller"
	"github.com/ron96g/beltwise/controlplane/internal/outbox"
	runtimepkg "github.com/ron96g/beltwise/controlplane/internal/runtime"
	"github.com/ron96g/beltwise/controlplane/internal/source"
)

const ownPRRefusal = `{"message":"Unprocessable Entity","errors":["Review Can not request changes on your own pull request"],"documentation_url":"https://docs.github.com/rest","status":"422"}`

// ownerGitHub is a fake GitHub that knows the token's user and the pull request's author and, like GitHub, refuses an
// APPROVE or REQUEST_CHANGES review from the author. me == "" makes GET /user fail (the pre-check cannot be made).
type ownerGitHub struct {
	mu       sync.Mutex
	me       string
	author   string
	refuse   string // a body to refuse every review with (HTTP 403), when set
	reviews  []map[string]any
	statuses []int
}

func (f *ownerGitHub) set(fn func(*ownerGitHub)) { f.mu.Lock(); fn(f); f.mu.Unlock() }

func (f *ownerGitHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/user":
		if f.me == "" {
			http.Error(w, `{"message":"Resource not accessible by integration"}`, http.StatusForbidden)
			return
		}
		_, _ = io.WriteString(w, `{"login":"`+f.me+`"}`)
	case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/pulls/7"):
		_, _ = io.WriteString(w, `{"number":7,"user":{"login":"`+f.author+`"}}`)
	case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/pulls/7/files"):
		if r.URL.Query().Get("page") != "1" {
			_, _ = io.WriteString(w, `[]`)
			return
		}
		_, _ = io.WriteString(w, `[{"filename":"src/server.js","patch":"@@ -10,3 +10,4 @@\n a\n b\n+c\n d"}]`)
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/pulls/7/reviews"):
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.reviews = append(f.reviews, body)
		switch {
		case f.refuse != "":
			f.statuses = append(f.statuses, http.StatusForbidden)
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, f.refuse)
		case body["event"] != "COMMENT" && strings.EqualFold(f.author, f.login()):
			f.statuses = append(f.statuses, http.StatusUnprocessableEntity)
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = io.WriteString(w, ownPRRefusal)
		default:
			f.statuses = append(f.statuses, http.StatusOK)
			_, _ = io.WriteString(w, `{"id":42,"state":"`+map[any]string{"COMMENT": "COMMENTED", "APPROVE": "APPROVED"}[body["event"]]+`"}`)
		}
	default:
		http.NotFound(w, r)
	}
}

// login is the user the token really belongs to, even when GET /user is not answered.
func (f *ownerGitHub) login() string {
	if f.me == "" {
		return "factory-bot"
	}
	return f.me
}

func (f *ownerGitHub) posted() []map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]map[string]any(nil), f.reviews...)
}

var c23Review = source.ReviewRequest{
	Event: "request-changes", CommitID: "abc", Body: "**Review verdict: partially-accepted**\n\nAdd a test.",
	Findings: []source.ReviewFinding{
		{Path: "src/server.js", Line: 12, Message: "Consider extracting the handler.", Suggestion: "handle()"},
		{Path: "src/other.js", Line: 3, Message: "outside the diff"},
	},
}

func postC23Review(t *testing.T, gh *ownerGitHub, review source.ReviewRequest) (map[string]any, error) {
	t.Helper()
	srv := httptest.NewServer(gh)
	t.Cleanup(srv.Close)
	conn := &source.GitHub{BaseURL: srv.URL}
	src := source.Source{Name: "prs", Type: "github-pr", Connection: source.Connection{Repo: "o/r"}}
	raw, err := conn.PostReview(context.Background(), src, "7", review)
	if err != nil {
		return nil, err
	}
	out := map[string]any{}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("result %s: %v", raw, err)
	}
	return out, nil
}

// assertDowngraded checks a COMMENT review carrying the requested review's findings, a body stating the verdict and the
// downgrade, and the recorded downgrade on the delivery result.
func assertDowngraded(t *testing.T, review, reference map[string]any, result map[string]any) {
	t.Helper()
	if review["event"] != "COMMENT" {
		t.Fatalf("event = %v, want COMMENT", review["event"])
	}
	got, _ := json.Marshal(review["comments"])
	want, _ := json.Marshal(reference["comments"])
	if string(got) != string(want) || string(got) == "null" {
		t.Fatalf("comments = %s, want the requested review's %s", got, want)
	}
	body, _ := review["body"].(string)
	for _, s := range []string{"Verdict: request changes", "authored this pull request", "**Review verdict: partially-accepted**", "Add a test.", "`src/other.js:3` — outside the diff"} {
		if !strings.Contains(body, s) {
			t.Fatalf("body misses %q:\n%s", s, body)
		}
	}
	d, _ := result["factoryDowngrade"].(map[string]any)
	if d["requestedEvent"] != "request-changes" || d["postedEvent"] != "comment" || d["reason"] != "own-pull-request" || result["id"] != float64(42) {
		t.Fatalf("result = %v, want the created review and the recorded downgrade", result)
	}
}

// referenceReview is what a non-author's REQUEST_CHANGES review posts, for comparing the findings.
func referenceReview(t *testing.T) map[string]any {
	gh := &ownerGitHub{me: "factory-bot", author: "alice"}
	if _, err := postC23Review(t, gh, c23Review); err != nil {
		t.Fatal(err)
	}
	return gh.posted()[0]
}

// AC-C23-1: when the token's user authored the pull request (checked before posting), the review is posted once as a
// COMMENT with the same inline findings, a body stating the verdict and why it is a comment, and the delivery result
// records the downgrade.
func TestAC_C23_1_OwnPullRequestReviewIsPostedAsAComment(t *testing.T) {
	ref := referenceReview(t)
	gh := &ownerGitHub{me: "factory-bot", author: "Factory-Bot"}
	result, err := postC23Review(t, gh, c23Review)
	if err != nil {
		t.Fatalf("PostReview: %v", err)
	}
	posted := gh.posted()
	if len(posted) != 1 {
		t.Fatalf("reviews posted = %d, want 1 (the pre-check avoids the refused attempt)", len(posted))
	}
	assertDowngraded(t, posted[0], ref, result)
}

// AC-C23-2: when the author cannot be checked, GitHub's "own pull request" refusal (422) is the fallback: the same
// review is posted again as a COMMENT with the same findings and the downgrade is recorded.
func TestAC_C23_2_OwnPullRequestRefusalFallsBackToAComment(t *testing.T) {
	ref := referenceReview(t)
	gh := &ownerGitHub{author: "factory-bot"} // GET /user is not answered
	result, err := postC23Review(t, gh, c23Review)
	if err != nil {
		t.Fatalf("PostReview: %v", err)
	}
	posted := gh.posted()
	if len(posted) != 2 || posted[0]["event"] != "REQUEST_CHANGES" || gh.statuses[0] != http.StatusUnprocessableEntity {
		t.Fatalf("reviews posted = %v (statuses %v), want the refused REQUEST_CHANGES then a COMMENT", len(posted), gh.statuses)
	}
	assertDowngraded(t, posted[1], ref, result)
}

// AC-C23-3: a review on someone else's pull request still posts REQUEST_CHANGES (and APPROVE) unchanged, with no
// downgrade recorded.
func TestAC_C23_3_NonAuthorReviewKeepsItsEvent(t *testing.T) {
	for _, event := range []string{"REQUEST_CHANGES", "APPROVE"} {
		gh := &ownerGitHub{me: "factory-bot", author: "alice"}
		review := c23Review
		review.Event = event
		result, err := postC23Review(t, gh, review)
		if err != nil {
			t.Fatalf("%s: %v", event, err)
		}
		posted := gh.posted()
		if len(posted) != 1 || posted[0]["event"] != event || strings.Contains(posted[0]["body"].(string), "authored this pull request") {
			t.Fatalf("%s: posted = %v", event, posted)
		}
		if _, ok := result["factoryDowngrade"]; ok {
			t.Fatalf("%s: a downgrade was recorded: %v", event, result)
		}
	}
}

// AC-C23-4: a refused write's error names the forge's own error texts on a readable first line (no raw JSON) and keeps
// the raw response on the next; it is permanent.
func TestAC_C23_4_ARefusedWriteNamesTheForgesReason(t *testing.T) {
	gh := &ownerGitHub{me: "factory-bot", author: "alice", refuse: `{"message":"Resource not accessible by integration","documentation_url":"x"}`}
	_, err := postC23Review(t, gh, c23Review)
	if err == nil || !outbox.IsPermanent(err) {
		t.Fatalf("err = %v, want a permanent error", err)
	}
	first, rest, _ := strings.Cut(err.Error(), "\n")
	if first != "GitHub refused the pull request review #7 on o/r (HTTP 403): Resource not accessible by integration" {
		t.Fatalf("first line = %q", first)
	}
	if !strings.Contains(rest, `"documentation_url":"x"`) {
		t.Fatalf("details = %q, want the raw response", rest)
	}
	var se *source.StatusError
	if !errors.As(err, &se) || se.Status != http.StatusForbidden {
		t.Fatalf("err = %T, want a typed *source.StatusError with the status", err)
	}
	// The raw part is bounded.
	gh.set(func(f *ownerGitHub) { f.refuse = `{"message":"x","pad":"` + strings.Repeat("a", 64<<10) + `"}` })
	_, err = postC23Review(t, gh, c23Review)
	if err == nil || len(err.Error()) > 5<<10 {
		t.Fatalf("error length = %d, want the raw response bounded", len(err.Error()))
	}
}

// AC-C23-5: pr-review end to end: a publication refused for good blocks the item with a readable reason naming the
// stage to restart; after the cause is fixed, a restart from publish-review posts the approved report (as a comment
// on the reviewer's own pull request) without re-running analyze or asking for approval again, and the item is Done.
func TestAC_C23_5_RestartFromPublishReviewReusesTheApprovedReport(t *testing.T) {
	gh := &ownerGitHub{me: "factory-bot", author: "factory-bot", refuse: `{"message":"Must have admin rights to Repository."}`}
	srv := httptest.NewServer(gh)
	t.Cleanup(srv.Close)

	workflow := workflowFromFile(t, filepath.Base(filepath.Join(definitionsRoot, "workflows", "pr-review.yaml")))
	item := itemOf("item-1", "pr-review")
	item.Spec.Revision = "abc"
	item.Spec.SourceRef = factoryv1.LocalRef{Name: "prs"}
	item.Spec.ExternalRef = &factoryv1.ExternalRef{ID: "7"}
	c := testClient(t, testScheme(t), withReviewAgents(workflow, item,
		stepAgent("code-researcher", "researcher system prompt", "coding"),
		stepAgent("reviewer", "reviewer system prompt", "coding"),
		artifactTypeResource(t, "signal"), artifactTypeResource(t, "research-notes"),
		artifactTypeResource(t, "pr-explanation"), artifactTypeResource(t, "pr-review-report"),
	)...)
	dp := runtimepkg.NewFake()
	dp.Done = true
	dp.Result = runtimepkg.RunResult{Status: runtimepkg.RunSucceeded, Outcome: "pass"}
	dp.Results = map[string]runtimepkg.RunResult{
		"item-1-analyze-research-change-r1": {Status: runtimepkg.RunSucceeded, Outcome: "pass",
			Artifacts: []runtimepkg.Artifact{{Type: "research-notes", Format: "markdown", Content: "# Research\n"}}},
		"item-1-analyze-explain-change-r1": {Status: runtimepkg.RunSucceeded, Outcome: "pass",
			Artifacts: []runtimepkg.Artifact{{Type: "pr-explanation", Format: "markdown", Content: "# Change\n"}}},
		"item-1-analyze-review-change-r1": {Status: runtimepkg.RunSucceeded, Outcome: "partially-accepted",
			Artifacts: []runtimepkg.Artifact{{Type: "pr-review-report", Format: "json", Content: prReviewReportJSON}}},
	}
	sources := &source.MemoryResolver{Sources: map[string]source.Source{"prs": {Name: "prs", Type: "github-pr", Connection: source.Connection{Repo: "o/r"}}}}
	// The pull request is merged once the review is posted (the follow-up phase, ADR-0172, ends at once).
	wi := &controller.WorkItemReconciler{Client: c, Scheme: testScheme(t), Outbox: &outbox.StoreOutbox{Client: c}, Sources: sources, Watchers: followUpStub("merged")}
	ar := &controller.AgentRunReconciler{Client: c, Scheme: testScheme(t), Provider: dp,
		Agents: &agent.K8sResolver{Client: c, Namespace: "default"}, ArtifactTypes: artifactResolver(c)}
	ap := &controller.ApprovalReconciler{Client: c, Scheme: testScheme(t)}
	connectors := source.NewRegistry()
	connectors.Register("github-pr", nil, nil)
	connectors.RegisterReviews("github-pr", &source.GitHub{BaseURL: srv.URL})
	handlers := outbox.NewRegistry()
	handlers.Register(&source.ReviewHandler{Sources: sources, Connectors: connectors})
	orr := &controller.OutboxMessageReconciler{Client: c, Scheme: testScheme(t), Handlers: handlers}
	deliver := func() {
		for _, m := range listOutboxMessages(t, c) {
			if _, err := orr.Reconcile(context.Background(), reconcileKey(m.Name)); err != nil {
				t.Fatal(err)
			}
		}
	}

	drive(t, wi, ar, c, "item-1", reached("AwaitingApproval"))
	approvals := listApprovals(t, c)
	approvals[0].Spec.Decision = "approve"
	if err := c.Update(context.Background(), &approvals[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := ap.Reconcile(context.Background(), reconcileKey(approvals[0].Name)); err != nil {
		t.Fatal(err)
	}
	drive(t, wi, ar, c, "item-1", func(i *factoryv1.WorkItem) bool { return i.Status.Phase == "Waiting" })
	deliver()
	blocked := drive(t, wi, ar, c, "item-1", reached("Blocked"))
	if want := `GitHub refused the pull request review #7 on o/r (HTTP 403): Must have admin rights to Repository. — fix the cause, then restart from "publish-review"`; !strings.Contains(blocked.Status.Message, want) || strings.Contains(blocked.Status.Message, "{") {
		t.Fatalf("blocked message = %q, want the readable reason and the restart stage", blocked.Status.Message)
	}
	runsBefore := len(listAgentRuns(t, c))

	// The cause is fixed (the token may post again); the human restarts from publish-review.
	gh.set(func(f *ownerGitHub) { f.refuse = "" })
	requestRestart(t, c, "item-1", "fix-1", "publish-review")
	drive(t, wi, ar, c, "item-1", func(i *factoryv1.WorkItem) bool { return i.Status.Phase == "Waiting" })
	deliver()
	done := drive(t, wi, ar, c, "item-1", reached("Done"))
	if done.Status.Stage != "await-replies" {
		t.Fatalf("stage = %q", done.Status.Stage)
	}
	if runs := len(listAgentRuns(t, c)); runs != runsBefore {
		t.Fatalf("agent runs = %d after the restart, want %d (analyze is not re-run)", runs, runsBefore)
	}
	if n := len(listApprovals(t, c)); n != 1 {
		t.Fatalf("approvals = %d, want the one approved review-verdict", n)
	}
	posted := gh.posted()
	last := posted[len(posted)-1]
	body, _ := last["body"].(string)
	if last["event"] != "COMMENT" || !strings.Contains(body, "Add a test for the endpoint.") || !strings.Contains(body, "authored this pull request") {
		t.Fatalf("posted review = %v, want the approved report as a comment", last)
	}
	var delivered *factoryv1.OutboxMessage
	for _, m := range listOutboxMessages(t, c) {
		if m.Status.Phase == factoryv1.OutboxDelivered {
			delivered = &m
		}
	}
	if delivered == nil || !strings.Contains(string(delivered.Status.Result.Raw), `"reason":"own-pull-request"`) {
		t.Fatalf("delivered message = %+v, want the recorded downgrade", delivered)
	}
}
