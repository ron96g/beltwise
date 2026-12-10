package acceptance

import (
	"context"
	"slices"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/prfeedback"
	"github.com/ron96g/beltwise/controlplane/internal/repository"
	"github.com/ron96g/beltwise/controlplane/internal/reviewmarker"
	"github.com/ron96g/beltwise/controlplane/internal/source"
)

var copilotBots = []string{"copilot-pull-request-reviewer[bot]", "Copilot"}

// AC-C25-1: Repository.spec.pullRequests.feedback.allowedBots resolves from the Repository CR through the
// Kubernetes-backed resolver; a repository without it allows no bot.
func TestAC_C25_1_AllowedBotsResolveFromTheRepositoryCR(t *testing.T) {
	withBots := &factoryv1.Repository{ObjectMeta: metav1.ObjectMeta{Name: "with-bots", Namespace: "default"},
		Spec: factoryv1.RepositorySpec{PullRequests: &factoryv1.RepositoryPullRequests{
			Feedback: &factoryv1.RepositoryPullRequestFeedback{AllowedBots: copilotBots}}}}
	plain := &factoryv1.Repository{ObjectMeta: metav1.ObjectMeta{Name: "plain", Namespace: "default"}}
	c := testClient(t, testScheme(t), withBots, plain)
	r := &repository.K8sResolver{Client: c, Namespace: "default"}
	got, err := r.Resolve(context.Background(), "with-bots")
	if err != nil || !slices.Equal(got.FeedbackBots, copilotBots) {
		t.Fatalf("FeedbackBots = %v, %v; want %v", got.FeedbackBots, err, copilotBots)
	}
	if got, err := r.Resolve(context.Background(), "plain"); err != nil || len(got.FeedbackBots) != 0 {
		t.Fatalf("plain FeedbackBots = %v, %v; want none", got.FeedbackBots, err)
	}
}

// copilotFeedback is GitHub Copilot's review (as copilot-pull-request-reviewer[bot]) and its inline thread (as
// Copilot), on top of the noise that never starts a round.
func copilotFeedback(f *fakeForge) {
	noise(f)
	f.reviews = append(f.reviews, map[string]any{"id": 101, "user": map[string]string{"login": "copilot-pull-request-reviewer[bot]", "type": "Bot"}, "state": "COMMENTED", "body": "Copilot reviewed 3 files"})
	f.comments = append(f.comments, map[string]any{"id": 201, "user": map[string]string{"login": "Copilot", "type": "Bot"}, "path": "main.go", "line": 3, "position": 2, "body": "possible nil dereference"})
}

// AC-C25-2: on a repository allowing GitHub Copilot's logins, Copilot's commenting review and its unresolved thread
// start exactly one feedback round that waits at the human triage gate.
func TestAC_C25_2_AnAllowedBotStartsOneTriagedRound(t *testing.T) {
	repos := map[string]repository.Repository{"repo-a": {Name: "repo-a", DefaultBranch: "aaaa", FeedbackBots: copilotBots}}
	rig, _, _ := newM37Rig(t, m37Item("github-issues"), repos)
	rig.forge.set(noise)
	rig.drive(t, approveShip, awaiting)
	rig.forge.set(copilotFeedback)
	got := rig.drive(t, nil, func(i *factoryv1.WorkItem) bool {
		return i.Status.Stage == "triage" && i.Status.Phase == "AwaitingApproval"
	})
	if pr := got.Status.PullRequest; pr.SeenReviewID != 101 || pr.SeenCommentID != 201 {
		t.Fatalf("seen marks = %d/%d, want 101/201", pr.SeenReviewID, pr.SeenCommentID)
	}
	for i := 0; i < 3; i++ {
		rig.drive(t, nil, func(*factoryv1.WorkItem) bool { return true })
	}
	if n := len(runsOfStage(t, rig.c, "triage")); n != 1 {
		t.Fatalf("triage runs = %d, want exactly 1", n)
	}
}

// AC-C25-3: without the allowlist the same Copilot feedback starts no round.
func TestAC_C25_3_ABotNotOnTheListStartsNoRound(t *testing.T) {
	rig, _, _ := newM37Rig(t, m37Item("github-issues"), nil)
	rig.forge.set(copilotFeedback)
	for i := 0; i < 4; i++ {
		rig.drive(t, approveShip, awaiting)
	}
	if n := len(runsOfStage(t, rig.c, "triage")); n != 0 {
		t.Fatalf("triage runs = %d without an allowlist, want 0", n)
	}
}

// AC-C25-4: the match is the exact login ignoring case; an allowed bot's approval, empty commenting review, resolved
// thread, or a factory-marked review never counts, and another bot never does.
func TestAC_C25_4_MatchingAndExclusions(t *testing.T) {
	allowed := []string{"Copilot"}
	if !prfeedback.Counts("copilot", source.AuthorBot, allowed) || prfeedback.Counts("copilot-x", source.AuthorBot, allowed) ||
		prfeedback.Counts("lint-bot", source.AuthorBot, allowed) || prfeedback.Counts("Copilot", source.AuthorFactory, allowed) ||
		!prfeedback.Counts("alice", source.AuthorHuman, nil) {
		t.Fatal("Counts does not match exact logins ignoring case, or counts another kind")
	}
	p := source.PRContext{
		Reviews: []source.PRReview{
			{ID: 1, Author: "Copilot", AuthorKind: source.AuthorBot, Verdict: "approve", Body: "ok"},
			{ID: 2, Author: "Copilot", AuthorKind: source.AuthorBot, Verdict: "comment", Body: "  "},
			{ID: 3, Author: "lint-bot", AuthorKind: source.AuthorBot, Verdict: "request-changes", Body: "style"},
			{ID: 4, Author: "Copilot", AuthorKind: source.AuthorBot, Verdict: "request-changes", Body: "x\n\n" + reviewmarker.Format("item-1", "x"), MarkedFor: "item-1"},
		},
		ReviewThreads: []source.PRThread{
			{ID: 5, Resolved: true, Comments: []source.PRComment{{Author: "Copilot", AuthorKind: source.AuthorBot, Body: "nit"}}},
		},
	}
	p.Attribute("item-1")
	if fb := prfeedback.NewFeedback(p, 0, 0, allowed); fb.Reviews+fb.Threads != 0 {
		t.Fatalf("feedback = %+v, want none", fb)
	}
}
