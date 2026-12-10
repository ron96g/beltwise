// Acceptance tests for the board's recency order (C38, ADR-0212): status.lastActivityAt and the summary's updatedAt.
// Registry: acceptance/criteria.yaml (ADR-0100).
package acceptance

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/controller"
	"github.com/ron96g/beltwise/controlplane/internal/transcript"
	"github.com/ron96g/beltwise/controlplane/internal/ui"
)

// AC-C38-1: against a real API server, the WorkItem controller sets status.lastActivityAt when phase, stage, round or
// message changes; a reconcile that only rewrites bookkeeping and a spec write leave it alone. The UI API's updatedAt
// is that time, or the creation time for an item whose status was never written.
func TestAC_C38_1_LastActivityAt(t *testing.T) {
	c := definitionClient(t)
	ctx := t.Context()
	scheme := c.Scheme()
	wf := workflowOf("c38-wf", stage("review", func(s *factoryv1.StageSpec) {
		s.Gate = &factoryv1.GateSpec{Type: "human-approval"}
	}))
	never := &factoryv1.WorkItem{
		ObjectMeta: metav1.ObjectMeta{Name: "c38-never", Namespace: "default"},
		Spec:       factoryv1.WorkItemSpec{Title: "never", SourceRef: factoryv1.LocalRef{Name: "manual"}},
	}
	item := itemOf("c38-item", "c38-wf")
	for _, o := range []*factoryv1.WorkItem{never, item} {
		if err := c.Create(ctx, o); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Delete(ctx, o) })
	}
	if err := c.Create(ctx, wf); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Delete(ctx, wf) })
	wi := &controller.WorkItemReconciler{Client: c, Scheme: scheme}

	for range 4 { // until the item waits at the gate
		reconcileItem(t, wi, "c38-item")
	}
	first := getItem(t, c, "c38-item")
	if first.Status.Phase != "AwaitingApproval" || first.Status.LastActivityAt == nil {
		t.Fatalf("a phase change must set lastActivityAt: %+v", first.Status)
	}
	stamp := first.Status.LastActivityAt.UTC()

	time.Sleep(1100 * time.Millisecond) // metav1.Time has second resolution
	first.Spec.Description = "a later spec write"
	if err := c.Update(ctx, first); err != nil {
		t.Fatal(err)
	}
	reconcileItem(t, wi, "c38-item") // observedGeneration moves; phase/stage/round/message do not
	reconcileItem(t, wi, "c38-item")
	again := getItem(t, c, "c38-item")
	if again.Status.ObservedGeneration != again.Generation {
		t.Fatalf("setup: the bookkeeping write did not happen: %+v", again.Status)
	}
	if !again.Status.LastActivityAt.UTC().Equal(stamp) {
		t.Fatalf("lastActivityAt moved on a bookkeeping/spec write: %v → %v", stamp, again.Status.LastActivityAt)
	}

	h := &ui.Handler{Client: c, Recorder: transcript.NewMemory(), Namespace: "default"}
	code, body := uiGet(t, uiServer(t, h), "/api/v1/workitems")
	if code != http.StatusOK {
		t.Fatalf("GET /api/v1/workitems = %d", code)
	}
	var raw []map[string]any
	if err := json.Unmarshal(body, &raw); err != nil {
		t.Fatal(err)
	}
	got := map[string]any{}
	for _, it := range raw {
		got[it["name"].(string)] = it["updatedAt"]
	}
	if want := stamp.Format(time.RFC3339); got["c38-item"] != want {
		t.Fatalf("updatedAt = %v, want lastActivityAt %s", got["c38-item"], want)
	}
	if want := getItem(t, c, "c38-never").CreationTimestamp.UTC().Format(time.RFC3339); got["c38-never"] != want {
		t.Fatalf("never-updated item: updatedAt = %v, want creation %s", got["c38-never"], want)
	}

	// A real change (approving the gate advances the item) moves it.
	time.Sleep(1100 * time.Millisecond)
	approveOpen(t, c, "review")
	reconcileItem(t, wi, "c38-item")
	moved := getItem(t, c, "c38-item")
	if moved.Status.Phase == again.Status.Phase && moved.Status.Message == again.Status.Message {
		t.Fatalf("setup: approving did not change the status: %+v", moved.Status)
	}
	if !moved.Status.LastActivityAt.UTC().After(stamp) {
		t.Fatalf("lastActivityAt did not move on a phase change: %v", moved.Status.LastActivityAt)
	}
}

// AC-C38-5: a watch gate's quiet polls inside a settle window do not move lastActivityAt: the watcher's waiting message
// is stable across polls (the window's length, never a countdown), so the status write is skipped.
func TestAC_C38_5_SettlePollsDoNotMoveLastActivity(t *testing.T) {
	rig := newP2Rig(t, p2Workflow(t, nil))
	rig.reviewed(t)
	rig.answer(p2FollowUp(`{"threadId":"502","verdict":"addressed"}`, ``))
	rig.forge.reply(502, "alice", false, "fixed in my head")
	settling := func(i *factoryv1.WorkItem) bool { return strings.Contains(i.Status.Message, "author to finish") }
	first := rig.drive(t, nil, settling)
	stamp := first.Status.LastActivityAt
	if stamp == nil {
		t.Fatal("entering the settle wait did not set lastActivityAt")
	}
	time.Sleep(1100 * time.Millisecond) // metav1.Time has second resolution
	rig.clock.set(t0.Add(30 * time.Second))
	again := rig.drive(t, nil, settling)
	rig.clock.set(t0.Add(90 * time.Second))
	again = rig.drive(t, nil, settling)
	if again.Status.Message != first.Status.Message || !again.Status.LastActivityAt.Equal(stamp) {
		t.Fatalf("a settle poll moved the item: %q@%v → %q@%v", first.Status.Message, stamp, again.Status.Message, again.Status.LastActivityAt)
	}
}
