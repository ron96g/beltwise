// Acceptance tests for C37 — automatic re-review at a pull request's new head before the verdict (ADR-0211).
// Registry: acceptance/criteria.yaml (ADR-0100).
package acceptance

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/autorebase"
	"github.com/ron96g/beltwise/controlplane/internal/controller"
	"github.com/ron96g/beltwise/controlplane/internal/repository"
	"github.com/ron96g/beltwise/controlplane/internal/restart"
)

// c37Moved is the time the pull request's new head was recorded by a sync (spec.upstream, ADR-0141).
var c37Moved = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

type c37Rig struct {
	*stepRig
	auto   *controller.AutoRebaseReconciler
	events *record.FakeRecorder
	now    time.Time
}

// newC37Rig drives a pull request review item to its verdict gate at revA, then records (as a sync does) that the pull
// request's head moved to revB. optIn sets Repository.spec.pullRequests.review.autoRebase.
func newC37Rig(t *testing.T, optIn bool) *c37Rig {
	t.Helper()
	rig := newStepRig(t)
	item := getItem(t, rig.c, "item-s")
	item.Spec.Revision = revA
	item.Spec.SourceRef = factoryv1.LocalRef{Name: "prs"}
	item.Spec.ExternalRef = &factoryv1.ExternalRef{ID: "887", URL: "https://github.com/o/r/pull/887"}
	item.Spec.RepositoryRefs = []factoryv1.LocalRef{{Name: "repo-a"}}
	if err := rig.c.Update(context.Background(), item); err != nil {
		t.Fatal(err)
	}
	ws := &factoryv1.Workspace{
		ObjectMeta: metav1.ObjectMeta{Name: "item-s-repo-a", Namespace: "default"},
		Spec:       factoryv1.WorkspaceSpec{WorkItemRef: factoryv1.LocalRef{Name: "item-s"}, RepositoryRef: factoryv1.LocalRef{Name: "repo-a"}, BaseRef: revA},
	}
	if err := rig.c.Create(context.Background(), ws); err != nil {
		t.Fatal(err)
	}
	ws.Status = factoryv1.WorkspaceStatus{Phase: factoryv1.WorkspaceReady, BaseCommit: revA, Path: "/tmp/ws"}
	if err := rig.c.Status().Update(context.Background(), ws); err != nil {
		t.Fatal(err)
	}
	rig.drive(atVerdict)
	item = getItem(t, rig.c, "item-s")
	item.Spec.Upstream = &factoryv1.UpstreamState{Revision: revB, UpdatedAt: &metav1.Time{Time: c37Moved}, ObservedAt: &metav1.Time{Time: c37Moved}}
	if err := rig.c.Update(context.Background(), item); err != nil {
		t.Fatal(err)
	}
	r := &c37Rig{stepRig: rig, events: record.NewFakeRecorder(20), now: c37Moved.Add(3 * time.Minute)}
	r.auto = &controller.AutoRebaseReconciler{
		Client:       rig.c,
		Repositories: &repository.MemoryResolver{Repos: map[string]repository.Repository{"repo-a": {Name: "repo-a", AutoRebase: optIn}}},
		Rebaser:      &restart.Rebaser{Client: rig.c, Refresher: c37Refresher{c: rig.c}},
		Events:       r.events,
		Now:          func() time.Time { return r.now },
	}
	return r
}

func (r *c37Rig) reconcile(t *testing.T) ctrl.Result {
	t.Helper()
	res, err := r.auto.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: "item-s"}})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func (r *c37Rig) assertNotRebased(t *testing.T, why string) {
	t.Helper()
	got := getItem(t, r.c, "item-s")
	if got.Spec.Revision != revA || (got.Spec.Restart != nil && strings.HasPrefix(got.Spec.Restart.ID, "rebase-")) {
		t.Fatalf("%s: re-pinned anyway: revision %q restart %+v", why, got.Spec.Revision, got.Spec.Restart)
	}
}

// AC-C37-1: with the repository opted in, a pull request item waiting at its verdict gate whose head moved is re-pinned
// at the new head and restarted from its first stage once the head has settled — through the console's Rebaser path,
// with a Normal event and the item message "re-reviewing at <sha>: the pull request moved"; the open verdict Approval is
// superseded.
func TestAC_C37_1_MovedHeadIsReReviewedAfterSettle(t *testing.T) {
	r := newC37Rig(t, true)
	r.reconcile(t)
	got := getItem(t, r.c, "item-s")
	if got.Spec.Revision != revB || got.Spec.Restart == nil || got.Spec.Restart.ID != autorebase.RestartID(revB) || got.Spec.Restart.Stage != "" {
		t.Fatalf("spec = revision %q restart %+v", got.Spec.Revision, got.Spec.Restart)
	}
	select {
	case e := <-r.events.Events:
		if !strings.Contains(e, "Normal AutoRebase re-reviewing at 9d0cb19: the pull request moved") {
			t.Fatalf("event = %q", e)
		}
	default:
		t.Fatal("no AutoRebase event")
	}
	key := types.NamespacedName{Name: "item-s", Namespace: "default"}
	if _, err := r.wi.Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatal(err)
	}
	got = getItem(t, r.c, "item-s")
	if got.Status.Stage != "analyze" || got.Status.RestartHandled != autorebase.RestartID(revB) ||
		got.Status.Message != "re-reviewing at 9d0cb19: the pull request moved" {
		t.Fatalf("status = stage %q handled %q message %q", got.Status.Stage, got.Status.RestartHandled, got.Status.Message)
	}
	var approvals factoryv1.ApprovalList
	if err := r.c.List(context.Background(), &approvals); err != nil {
		t.Fatal(err)
	}
	if len(approvals.Items) == 0 {
		t.Fatal("no verdict approval was created")
	}
	for _, a := range approvals.Items {
		if !factoryv1.IsSuperseded(a.Labels) && a.Status.Phase != "Superseded" {
			t.Fatalf("approval %s of the old head is still open", a.Name)
		}
	}
}

// AC-C37-2: a repository that does not opt in keeps today's behaviour: nothing is re-pinned automatically.
func TestAC_C37_2_OptOutDoesNothing(t *testing.T) {
	r := newC37Rig(t, false)
	if res := r.reconcile(t); res.RequeueAfter != 0 {
		t.Fatalf("requeue = %v", res.RequeueAfter)
	}
	r.assertNotRebased(t, "opt-out")
}

// AC-C37-3: within the settle window (default 2m, the feedback watcher's, or the repository's settleSeconds) nothing is
// restarted; the reconciler requeues for the rest of the window and acts once the head stayed unchanged that long.
func TestAC_C37_3_SettleWindowDebounces(t *testing.T) {
	r := newC37Rig(t, true)
	r.now = c37Moved.Add(30 * time.Second)
	res := r.reconcile(t)
	if res.RequeueAfter != 90*time.Second {
		t.Fatalf("requeue = %v, want 1m30s", res.RequeueAfter)
	}
	r.assertNotRebased(t, "within settle")
	// A repository settle override is honoured.
	r.auto.Repositories = &repository.MemoryResolver{Repos: map[string]repository.Repository{"repo-a": {Name: "repo-a", AutoRebase: true, AutoRebaseSettle: 10 * time.Minute}}}
	r.now = c37Moved.Add(3 * time.Minute)
	if res := r.reconcile(t); res.RequeueAfter != 7*time.Minute {
		t.Fatalf("requeue with override = %v, want 7m", res.RequeueAfter)
	}
	r.assertNotRebased(t, "within the override")
	r.now = c37Moved.Add(10 * time.Minute)
	r.reconcile(t)
	if got := getItem(t, r.c, "item-s"); got.Spec.Revision != revB {
		t.Fatalf("after settle: revision %q", got.Spec.Revision)
	}
}

// AC-C37-4: nothing is restarted while a publication is in flight, after the review was posted (P2's watcher owns new
// commits from then on), once the verdict Approval is approved, or when the item is Done/Closed.
func TestAC_C37_4_OnlyBeforeTheVerdict(t *testing.T) {
	ctx := context.Background()
	outbox := func(t *testing.T, r *c37Rig, phase factoryv1.OutboxPhase) {
		item := getItem(t, r.c, "item-s")
		msg := &factoryv1.OutboxMessage{
			ObjectMeta: metav1.ObjectMeta{Name: "item-s-publish", Namespace: "default", OwnerReferences: []metav1.OwnerReference{{
				APIVersion: factoryv1.GroupVersion.String(), Kind: "WorkItem", Name: "item-s", UID: item.UID}}},
			Spec: factoryv1.OutboxMessageSpec{Action: "publish-pr-review", ExternalID: "887"},
		}
		if err := r.c.Create(ctx, msg); err != nil {
			t.Fatal(err)
		}
		if phase != "" {
			msg.Status.Phase = phase
			if err := r.c.Status().Update(ctx, msg); err != nil {
				t.Fatal(err)
			}
		}
	}
	t.Run("publication in flight", func(t *testing.T) {
		r := newC37Rig(t, true)
		outbox(t, r, "")
		r.reconcile(t)
		r.assertNotRebased(t, "in flight")
	})
	t.Run("review posted", func(t *testing.T) {
		r := newC37Rig(t, true)
		outbox(t, r, factoryv1.OutboxDelivered)
		r.reconcile(t)
		r.assertNotRebased(t, "posted")
	})
	t.Run("verdict approved", func(t *testing.T) {
		r := newC37Rig(t, true)
		var approvals factoryv1.ApprovalList
		if err := r.c.List(ctx, &approvals); err != nil || len(approvals.Items) == 0 {
			t.Fatalf("approvals: %v", err)
		}
		a := approvals.Items[0]
		a.Spec.Decision = "approve"
		if err := r.c.Update(ctx, &a); err != nil {
			t.Fatal(err)
		}
		r.reconcile(t)
		r.assertNotRebased(t, "approved")
	})
	for _, phase := range []factoryv1.WorkItemPhase{"Done", "Closed"} {
		t.Run(string(phase), func(t *testing.T) {
			r := newC37Rig(t, true)
			item := getItem(t, r.c, "item-s")
			item.Status.Phase = phase
			if err := r.c.Status().Update(ctx, item); err != nil {
				t.Fatal(err)
			}
			r.reconcile(t)
			r.assertNotRebased(t, string(phase))
		})
	}
}

// AC-C37-5: repeated reconciles restart once per head (a deterministic restart id derived from the head sha); a newer
// head is a new restart.
func TestAC_C37_5_OneRestartPerHead(t *testing.T) {
	r := newC37Rig(t, true)
	r.reconcile(t)
	first := getItem(t, r.c, "item-s")
	for i := 0; i < 3; i++ {
		r.reconcile(t)
	}
	again := getItem(t, r.c, "item-s")
	if again.ResourceVersion != first.ResourceVersion || again.Spec.Restart.ID != autorebase.RestartID(revB) {
		t.Fatalf("a repeated reconcile wrote again: restart %+v", again.Spec.Restart)
	}
	if n := len(r.events.Events); n != 1 {
		t.Fatalf("events = %d, want 1", n)
	}
	// The engine handles it; then the head moves again and settles: a second, distinct restart.
	key := types.NamespacedName{Name: "item-s", Namespace: "default"}
	if _, err := r.wi.Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatal(err)
	}
	const revC = "c0ffee0000000000000000000000000000000000"
	item := getItem(t, r.c, "item-s")
	moved := c37Moved.Add(time.Hour)
	item.Spec.Upstream = &factoryv1.UpstreamState{Revision: revC, ObservedAt: &metav1.Time{Time: moved}}
	if err := r.c.Update(context.Background(), item); err != nil {
		t.Fatal(err)
	}
	r.now = moved.Add(5 * time.Minute)
	r.reconcile(t)
	r.reconcile(t)
	got := getItem(t, r.c, "item-s")
	if got.Spec.Revision != revC || got.Spec.Restart.ID != autorebase.RestartID(revC) || got.Spec.Restart.ID == autorebase.RestartID(revB) {
		t.Fatalf("second head: revision %q restart %+v", got.Spec.Revision, got.Spec.Restart)
	}
}

// c37Refresher stands in for the source fetch the Rebaser performs before re-pinning (ADR-0186); these tests set
// spec.upstream directly, so the fetch observes the current item unchanged.
type c37Refresher struct{ c client.Client }

func (r c37Refresher) Refresh(ctx context.Context, namespace, item string) (*factoryv1.WorkItem, error) {
	var wi factoryv1.WorkItem
	if err := r.c.Get(ctx, client.ObjectKey{Namespace: namespace, Name: item}, &wi); err != nil {
		return nil, err
	}
	return &wi, nil
}

// approvingRebaser approves the verdict between the reconciler's decision and the Rebaser's patch (a human racing it).
type approvingRebaser struct {
	c     client.Client
	inner autorebase.Rebaser
}

func (a approvingRebaser) RebaseTo(ctx context.Context, ns, name, rev, id, reason string) error {
	var approvals factoryv1.ApprovalList
	if err := a.c.List(ctx, &approvals); err != nil {
		return err
	}
	for i := range approvals.Items {
		approvals.Items[i].Spec.Decision = "approve"
		if err := a.c.Update(ctx, &approvals.Items[i]); err != nil {
			return err
		}
	}
	return a.inner.RebaseTo(ctx, ns, name, rev, id, reason)
}

// AC-C37-4 (race): a verdict approved after the decision but before the patch is re-checked by the Rebaser, which
// refuses; nothing is re-pinned and no AutoRebase event is emitted.
func TestAC_C37_4_ApprovalRacingTheRebaseIsRefused(t *testing.T) {
	r := newC37Rig(t, true)
	r.auto.Rebaser = approvingRebaser{c: r.c, inner: &restart.Rebaser{Client: r.c, Refresher: c37Refresher{c: r.c}}}
	if res := r.reconcile(t); res.RequeueAfter == 0 {
		t.Fatal("a refused rebase should be re-decided")
	}
	r.assertNotRebased(t, "approved during the rebase")
	if n := len(r.events.Events); n != 0 {
		t.Fatalf("events = %d, want 0", n)
	}
	// The next decision sees the approval and stops for good.
	r.auto.Rebaser = &restart.Rebaser{Client: r.c, Refresher: c37Refresher{c: r.c}}
	if res := r.reconcile(t); res.RequeueAfter != 0 {
		t.Fatalf("after approval requeue = %v", res.RequeueAfter)
	}
	r.assertNotRebased(t, "approved")
}

// AC-C37-3 (refresh touch): the window runs from the source's update time; a later refresh that only stamps
// observedAt (the "last checked" time) does not restart it.
func TestAC_C37_3_RefreshDoesNotRestartTheWindow(t *testing.T) {
	r := newC37Rig(t, true)
	item := getItem(t, r.c, "item-s")
	item.Spec.Upstream.ObservedAt = &metav1.Time{Time: r.now.Add(-5 * time.Second)}
	if err := r.c.Update(context.Background(), item); err != nil {
		t.Fatal(err)
	}
	r.reconcile(t)
	if got := getItem(t, r.c, "item-s"); got.Spec.Revision != revB {
		t.Fatalf("a refresh touch delayed the re-review: revision %q", got.Spec.Revision)
	}
}

// AC-C37-1 (envtest): with the reconciler running in a manager against a real API server, a sync recording a new head
// in spec.upstream (a spec change) triggers the reconcile and the item is re-pinned; the reconciler's RBAC markers
// grant what it uses.
func TestAC_C37_1_SyncedHeadTriggersTheReconcile(t *testing.T) {
	c := definitionClient(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ns := "c37-envtest"
	if err := c.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}}); err != nil {
		t.Fatal(err)
	}
	mgr, err := ctrl.NewManager(defEnv.Config, ctrl.Options{Scheme: c.Scheme(), Metrics: metricsserver.Options{BindAddress: "0"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := (&controller.AutoRebaseReconciler{
		Client:       mgr.GetClient(),
		Repositories: &repository.MemoryResolver{Repos: map[string]repository.Repository{"repo-a": {Name: "repo-a", AutoRebase: true}}},
		Rebaser:      &restart.Rebaser{Client: mgr.GetClient(), Refresher: c37Refresher{c: c}},
		Now:          func() time.Time { return c37Moved.Add(time.Hour) },
	}).SetupWithManager(mgr); err != nil {
		t.Fatal(err)
	}
	go func() { _ = mgr.Start(ctx) }()
	item := &factoryv1.WorkItem{
		ObjectMeta: metav1.ObjectMeta{Name: "pr-887", Namespace: ns},
		Spec: factoryv1.WorkItemSpec{Title: "PR 887", Revision: revA, SourceRef: factoryv1.LocalRef{Name: "prs"},
			RepositoryRefs: []factoryv1.LocalRef{{Name: "repo-a"}},
			ExternalRef:    &factoryv1.ExternalRef{ID: "887", URL: "https://github.com/o/r/pull/887"}},
	}
	if err := c.Create(ctx, item); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond) // the reconciler sees the item at its head first
	item.Spec.Upstream = &factoryv1.UpstreamState{Revision: revB, UpdatedAt: &metav1.Time{Time: c37Moved}, ObservedAt: &metav1.Time{Time: c37Moved}}
	if err := c.Update(ctx, item); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		var got factoryv1.WorkItem
		if err := c.Get(ctx, types.NamespacedName{Namespace: ns, Name: "pr-887"}, &got); err != nil {
			t.Fatal(err)
		}
		if got.Spec.Revision == revB && got.Spec.Restart != nil && got.Spec.Restart.ID == autorebase.RestartID(revB) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("not re-pinned: revision %q restart %+v", got.Spec.Revision, got.Spec.Restart)
		}
		time.Sleep(100 * time.Millisecond)
	}
	role, err := os.ReadFile("../../config/rbac/role.yaml")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"approvals", "outboxmessages", "workitems", "patch"} {
		if !strings.Contains(string(role), want) {
			t.Fatalf("role.yaml lacks %q", want)
		}
	}
}
