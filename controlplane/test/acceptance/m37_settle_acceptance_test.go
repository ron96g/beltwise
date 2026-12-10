// Acceptance tests for ADR-0164 (amends ADR-0161): commenting reviews count, a settle window batches a burst of
// feedback into one round, and a round takes the marks of what its triage read. Same rig as m37_acceptance_test.go,
// with a controlled clock on the watcher. Registry: acceptance/criteria.yaml.
package acceptance

import (
	"strings"
	"sync"
	"testing"
	"time"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/reviewmarker"
	"github.com/ron96g/beltwise/controlplane/internal/workflow"
)

// testClock is the watcher's clock; unset, it is the wall clock.
type testClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.t.IsZero() {
		return time.Now()
	}
	return c.t
}

func (c *testClock) set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = t
}

var t0 = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

func ts(t time.Time) string { return t.Format(time.RFC3339) }

func review(id int, login, kind, state, body string, at time.Time) map[string]any {
	return map[string]any{"id": id, "user": map[string]string{"login": login, "type": kind}, "state": state, "body": body, "submitted_at": ts(at)}
}

func thread(id int, login, body string, at time.Time) map[string]any {
	return map[string]any{"id": id, "user": map[string]string{"login": login, "type": "User"}, "path": "main.go", "line": 3, "position": 2, "body": body, "created_at": ts(at)}
}

func atTriage(i *factoryv1.WorkItem) bool {
	return i.Status.Stage == "triage" && i.Status.Phase == "AwaitingApproval"
}

func waitingToSettle(i *factoryv1.WorkItem) bool {
	return i.Status.Stage == "await-feedback" && strings.Contains(i.Status.Message, "waiting") && strings.Contains(i.Status.Message, "for the reviewer to finish")
}

// AC-M37-21: a human's commenting review with a body starts a round; the factory's marked commenting review, a bot's
// commenting review, an approval and an empty commenting review start none.
func TestAC_M37_21_ACommentingHumanReviewStartsARound(t *testing.T) {
	rig, _, _ := newM37Rig(t, m37Item("github-issues"), nil)
	rig.clock.set(t0)
	old := t0.Add(-time.Hour)
	rig.forge.set(func(f *fakeForge) {
		f.reviews = []map[string]any{
			review(11, "factory", "User", "COMMENTED", "notes\n\n"+reviewmarker.Format("item-1", "x"), old),
			review(12, "lint-bot", "Bot", "COMMENTED", "style nits", old),
			review(13, "bob", "User", "APPROVED", "lgtm, one thought", old),
			review(14, "bob", "User", "COMMENTED", "  ", old),
		}
	})
	rig.drive(t, approveShip, awaiting)
	for i := 0; i < 3; i++ {
		rig.drive(t, approveShip, awaiting)
	}
	if n := len(runsOfStage(t, rig.c, "triage")); n != 0 {
		t.Fatalf("triage runs = %d on factory/bot/approve/empty commenting reviews, want 0", n)
	}
	// A commenting review submitted long before (an existing review newer than the marks) starts a round at once.
	rig.forge.set(func(f *fakeForge) {
		f.reviews = append(f.reviews, review(6132940262, "alice", "User", "COMMENTED", "please split this function", old))
	})
	got := rig.drive(t, nil, atTriage)
	if got.Status.PullRequest.SeenReviewID != 6132940262 {
		t.Fatalf("seenReviewId = %d, want 6132940262", got.Status.PullRequest.SeenReviewID)
	}
	for i := 0; i < 3; i++ {
		rig.drive(t, nil, func(*factoryv1.WorkItem) bool { return true })
	}
	if n := len(runsOfStage(t, rig.c, "triage")); n != 1 {
		t.Fatalf("triage runs = %d, want 1", n)
	}
}

// AC-M37-22: five comments 1–5 s apart start exactly one round, after the settle window has passed since the last.
func TestAC_M37_22_ABurstOfCommentsIsOneRoundAfterTheSettleWindow(t *testing.T) {
	rig, _, _ := newM37Rig(t, m37Item("github-issues"), nil)
	rig.clock.set(t0)
	rig.drive(t, approveShip, awaiting)
	at := t0
	for i := 0; i < 5; i++ {
		at = at.Add(time.Duration(i+1) * time.Second)
		rig.clock.set(at)
		id := 301 + i
		rig.forge.set(func(f *fakeForge) { f.comments = append(f.comments, thread(id, "alice", "point", at)) })
		got := rig.drive(t, nil, waitingToSettle)
		if !strings.Contains(got.Status.Message, "#7") || !strings.Contains(got.Status.Message, "2m") {
			t.Fatalf("message = %q, want the PR and the 2m window", got.Status.Message)
		}
	}
	rig.clock.set(at.Add(119 * time.Second))
	rig.drive(t, nil, waitingToSettle)
	if n := len(runsOfStage(t, rig.c, "triage")); n != 0 {
		t.Fatalf("triage runs = %d inside the window, want 0", n)
	}
	rig.clock.set(at.Add(121 * time.Second))
	got := rig.drive(t, nil, atTriage)
	if got.Status.PullRequest.SeenCommentID != 305 {
		t.Fatalf("seenCommentId = %d, want 305", got.Status.PullRequest.SeenCommentID)
	}
	if n := len(runsOfStage(t, rig.c, "triage")); n != 1 {
		t.Fatalf("triage runs = %d, want exactly 1", n)
	}
}

// AC-M37-23: feedback landing between detection and the triage snapshot is in the snapshot, the round takes its marks,
// and it starts no second round.
func TestAC_M37_23_FeedbackBeforeTheSnapshotIsInThisRound(t *testing.T) {
	rig, _, _ := newM37Rig(t, m37Item("github-issues"), nil)
	rig.drive(t, approveShip, awaiting)
	rig.forge.set(func(f *fakeForge) { f.comments = []map[string]any{thread(201, "alice", "off by one", t0)} })
	rig.drive(t, nil, func(i *factoryv1.WorkItem) bool { return i.Status.Stage == "triage" })
	if n := len(runsOfStage(t, rig.c, "triage")); n != 0 {
		t.Fatalf("the triage run started before the late comment could land (%d runs)", n)
	}
	rig.forge.set(func(f *fakeForge) {
		f.comments = append(f.comments, thread(202, "alice", "and rename x", t0.Add(time.Second)))
	})
	rig.drive(t, nil, atTriage)
	snap := prContextOf(t, rig, "triage")
	if !strings.Contains(snap, "and rename x") {
		t.Fatalf("the triage snapshot misses the late comment: %s", snap)
	}
	got := rig.drive(t, approveAll, awaiting)
	if got.Status.PullRequest.SeenCommentID != 202 || got.Status.PullRequest.FeedbackRound != 0 {
		t.Fatalf("pullRequest = %+v, want seenCommentId 202 and no pending round", got.Status.PullRequest)
	}
	for i := 0; i < 3; i++ {
		rig.drive(t, approveAll, awaiting)
	}
	if n := len(runsOfStage(t, rig.c, "triage")); n != 1 {
		t.Fatalf("triage runs = %d, want 1", n)
	}
}

// AC-M37-24: feedback arriving during an in-flight round does not interrupt it; it starts exactly one next round after
// the ship and the settle window.
func TestAC_M37_24_FeedbackDuringARoundStartsOneNextRound(t *testing.T) {
	rig, _, _ := newM37Rig(t, m37Item("github-issues"), nil)
	rig.clock.set(t0)
	rig.drive(t, approveShip, awaiting)
	rig.forge.set(func(f *fakeForge) {
		f.comments = []map[string]any{thread(201, "alice", "off by one", t0.Add(-time.Hour))}
	})
	rig.drive(t, nil, atTriage)
	late := t0.Add(10 * time.Second)
	rig.clock.set(late)
	rig.forge.set(func(f *fakeForge) { f.comments = append(f.comments, thread(250, "alice", "one more", late)) })
	got := rig.drive(t, approveAll, func(i *factoryv1.WorkItem) bool {
		return waitingToSettle(i) || atTriage(i) && len(runsOfStage(t, rig.c, "triage")) > 1
	})
	if !waitingToSettle(got) {
		t.Fatalf("the late comment did not wait for the settle window: stage=%s message=%q", got.Status.Stage, got.Status.Message)
	}
	if n := len(runsOfStage(t, rig.c, "triage")); n != 1 {
		t.Fatalf("triage runs = %d before the next round, want 1 (the round was interrupted)", n)
	}
	rig.clock.set(late.Add(3 * time.Minute))
	got = rig.drive(t, nil, func(i *factoryv1.WorkItem) bool { return atTriage(i) && i.Status.PullRequest.SeenCommentID == 250 })
	for i := 0; i < 3; i++ {
		rig.drive(t, nil, func(*factoryv1.WorkItem) bool { return true })
	}
	if n := len(runsOfStage(t, rig.c, "triage")); n != 2 {
		t.Fatalf("triage runs = %d, want exactly 2", n)
	}
	_ = got
}

// AC-M37-25: the settle window is the watch gate's settleSeconds, shown in the item's message; only a watch gate may
// declare it.
func TestAC_M37_25_TheSettleWindowIsConfigurableAndVisible(t *testing.T) {
	wf := m37Workflow()
	thirty := int32(30)
	for i := range wf.Spec.Phases[0].Stages {
		if wf.Spec.Phases[0].Stages[i].Name == "await-feedback" {
			wf.Spec.Phases[0].Stages[i].Gate.SettleSeconds = &thirty
		}
	}
	item := m37Item("github-issues")
	item.Spec.WorkflowRef = &factoryv1.LocalRef{Name: "m37-thirty"}
	wf.Name = "m37-thirty"
	rig, _, _ := newM37Rig(t, item, nil, wf)
	rig.clock.set(t0)
	rig.drive(t, approveShip, awaiting)
	rig.forge.set(func(f *fakeForge) { f.comments = []map[string]any{thread(201, "alice", "off by one", t0)} })
	got := rig.drive(t, nil, waitingToSettle)
	if want := "new feedback on #7 — waiting 30s for the reviewer to finish"; got.Status.Message != want {
		t.Fatalf("message = %q, want %q", got.Status.Message, want)
	}
	rig.clock.set(t0.Add(31 * time.Second))
	rig.drive(t, nil, atTriage)

	bad := m37Workflow()
	bad.Spec.Phases[0].Stages[1].Gate.SettleSeconds = &thirty
	if _, err := workflow.Compile(bad); err == nil || !strings.Contains(err.Error(), "settleSeconds") {
		t.Fatalf("settleSeconds on a human-approval gate: %v, want refused", err)
	}
}

func prContextOf(t *testing.T, rig *m37Rig, stage string) string {
	t.Helper()
	for _, a := range listArtifacts(t, rig.c) {
		if a.Spec.ArtifactTypeRef.Name == "pr-context" && a.Spec.Stage == stage {
			return a.Spec.Content
		}
	}
	t.Fatalf("no pr-context artifact of stage %s", stage)
	return ""
}
