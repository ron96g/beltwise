// Acceptance tests for M30 — re-fetch an item's latest source state (ADR-0141).
// Registry: acceptance/criteria.yaml (ADR-0100).
package acceptance

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/restart"
	"github.com/ron96g/beltwise/controlplane/internal/source"
	"github.com/ron96g/beltwise/controlplane/internal/transcript"
	"github.com/ron96g/beltwise/controlplane/internal/ui"
)

const (
	revA = "bbe4e71726144d191cb4ee1ab9cd09c4910ab7b9"
	revB = "9d0cb19aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
)

// prFetcher is a pull-request connector stub whose head moves; it implements the optional ItemGetter.
type prFetcher struct {
	head    string
	updated time.Time
	gets    int
	err     error
}

func (f *prFetcher) item() source.Item {
	return source.Item{ExternalID: "887", Title: "feat: listeners", Description: "body", URL: "https://github.com/o/r/pull/887",
		Revision: f.head, UpdatedAt: f.updated}
}
func (f *prFetcher) Fetch(context.Context, source.Source) ([]source.Item, error) {
	if f.err != nil {
		return nil, f.err
	}
	return []source.Item{f.item()}, nil
}
func (f *prFetcher) Get(_ context.Context, _ source.Source, id string) (source.Item, error) {
	f.gets++
	if f.err != nil {
		return source.Item{}, f.err
	}
	return f.item(), nil
}

func prSyncer(c client.Client, f *prFetcher) *source.Syncer {
	reg := source.NewRegistry()
	reg.Register("stub-pr", f, nil)
	return &source.Syncer{Client: c, Namespace: "default", Connectors: reg, Sources: &source.MemoryResolver{Sources: map[string]source.Source{
		"prs": {Name: "prs", Type: "stub-pr", Defaults: source.Defaults{WorkflowRef: "steps-wf"}},
	}}}
}

// AC-M30-1: a sync records the source's latest revision and update time in spec.upstream and never moves the pinned
// spec.revision; an unchanged re-sync writes nothing.
func TestAC_M30_1_SyncObservesWithoutMovingTheRevision(t *testing.T) {
	scheme := testScheme(t)
	c := testClient(t, scheme)
	f := &prFetcher{head: revA, updated: time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)}
	syncer := prSyncer(c, f)
	if created, _, err := syncer.Sync(context.Background(), "prs"); err != nil || created != 1 {
		t.Fatalf("first sync = %d %v", created, err)
	}
	f.head, f.updated = revB, time.Date(2026, 11, 30, 14, 1, 0, 0, time.UTC)
	if _, updated, err := syncer.Sync(context.Background(), "prs"); err != nil || updated != 1 {
		t.Fatalf("re-sync = %d %v", updated, err)
	}
	item := getItem(t, c, "prs-887")
	if item.Spec.Revision != revA || item.Spec.Upstream == nil || item.Spec.Upstream.Revision != revB ||
		!item.Spec.Upstream.UpdatedAt.Time.Equal(f.updated) || item.Spec.Upstream.ObservedAt == nil {
		t.Fatalf("spec = revision %q upstream %+v", item.Spec.Revision, item.Spec.Upstream)
	}
	if _, updated, _ := syncer.Sync(context.Background(), "prs"); updated != 0 {
		t.Fatalf("an unchanged re-sync wrote %d items", updated)
	}
}

// AC-M30-2: `POST /api/v1/workitems/{name}/refresh` re-fetches just that item through the connector's ItemGetter and
// answers {revision, latest, changed}; an unknown item is 404, a manual item 409, a non-POST 405, nil port 503.
func TestAC_M30_2_RefreshRoute(t *testing.T) {
	scheme := testScheme(t)
	c := testClient(t, scheme, itemOf("manual-1", "steps-wf"))
	f := &prFetcher{head: revA, updated: time.Now().UTC().Truncate(time.Second)}
	syncer := prSyncer(c, f)
	if _, _, err := syncer.Sync(context.Background(), "prs"); err != nil {
		t.Fatal(err)
	}
	f.head = revB
	base := uiServer(t, &ui.Handler{Client: c, Recorder: transcript.NewMemory(), Namespace: "default", Refresher: source.UIRefresher{Syncer: syncer}})
	code, out := uiPostJSON(t, base, "/api/v1/workitems/prs-887/refresh", `{}`)
	if code != http.StatusOK {
		t.Fatalf("refresh = %d %s", code, out)
	}
	var res ui.RefreshResult
	_ = json.Unmarshal(out, &res)
	if res.Revision != revA || res.Latest == nil || res.Latest.Revision != revB || !res.Changed || f.gets != 1 {
		t.Fatalf("refresh = %+v (gets %d)", res, f.gets)
	}
	if got := getItem(t, c, "prs-887"); got.Spec.Revision != revA {
		t.Fatalf("refresh moved the revision to %s", got.Spec.Revision)
	}
	if code, _ := uiPostJSON(t, base, "/api/v1/workitems/nope/refresh", `{}`); code != http.StatusNotFound {
		t.Fatalf("unknown = %d", code)
	}
	if code, _ := uiPostJSON(t, base, "/api/v1/workitems/manual-1/refresh", `{}`); code != http.StatusConflict {
		t.Fatalf("manual = %d", code)
	}
	if code, _ := uiGet(t, base, "/api/v1/workitems/prs-887/refresh"); code != http.StatusMethodNotAllowed {
		t.Fatalf("GET = %d", code)
	}
	if code, _ := uiPostJSON(t, uiServer(t, &ui.Handler{Client: c, Namespace: "default"}), "/api/v1/workitems/prs-887/refresh", `{}`); code != http.StatusServiceUnavailable {
		t.Fatalf("nil port = %d", code)
	}
	_, detail := uiGet(t, base, "/api/v1/workitems/prs-887")
	var d ui.ItemDetail
	_ = json.Unmarshal(detail, &d)
	if !d.Item.Outdated || d.Item.Revision != revA || d.Item.Upstream.Revision != revB {
		t.Fatalf("item summary = %+v", d.Item)
	}
}

// AC-M30-3: the connector reads one pull request (its head sha and update time) and one issue by number.
func TestAC_M30_3_ConnectorGetsOneItem(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/o/r/pulls/887":
			_, _ = io.WriteString(w, `{"number":887,"title":"feat","body":"b","html_url":"https://github.com/o/r/pull/887","updated_at":"2026-11-30T14:01:00Z","head":{"sha":"`+revB+`"}}`)
		case "/repos/o/r/issues/12":
			_, _ = io.WriteString(w, `{"number":12,"title":"bug","body":"b","html_url":"https://github.com/o/r/issues/12","updated_at":"2026-11-30T09:00:00Z"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	gh := &source.GitHub{BaseURL: srv.URL}
	src := source.Source{Name: "s", Connection: source.Connection{Repo: "o/r"}}
	pr, err := source.GitHubPullRequests{GitHub: gh}.Get(context.Background(), src, "887")
	if err != nil || pr.Revision != revB || pr.UpdatedAt.Format(time.RFC3339) != "2026-11-30T14:01:00Z" || pr.ExternalID != "887" {
		t.Fatalf("pull = %+v %v", pr, err)
	}
	issue, err := gh.Get(context.Background(), src, "12")
	if err != nil || issue.Revision != "" || issue.Title != "bug" || issue.UpdatedAt.IsZero() {
		t.Fatalf("issue = %+v %v", issue, err)
	}
	var _ source.ItemGetter = gh
	var _ source.ItemGetter = source.GitHubPullRequests{GitHub: gh}
}

// AC-M30-4: re-review at latest re-pins spec.revision at the observed upstream revision and restarts from the first
// stage: the old runs are superseded, the candidate commit is reset, and the Workspace is re-prepared at the new head.
// It is refused (409) while a publication of the old revision is in flight, when already at the latest revision, and
// for an item without an upstream revision.
func TestAC_M30_4_ReReviewAtLatest(t *testing.T) {
	rig := newStepRigFor(t, "prs-887")
	item := getItem(t, rig.c, "prs-887")
	item.Spec.Revision = revA
	item.Spec.SourceRef = factoryv1.LocalRef{Name: "prs"}
	item.Spec.ExternalRef = &factoryv1.ExternalRef{ID: "887", URL: "https://github.com/o/r/pull/887"}
	item.Spec.RepositoryRefs = []factoryv1.LocalRef{{Name: "repo-a"}}
	if err := rig.c.Update(context.Background(), item); err != nil {
		t.Fatal(err)
	}
	f := &prFetcher{head: "", updated: time.Date(2026, 11, 30, 14, 1, 0, 0, time.UTC)}
	syncer := prSyncer(rig.c, f)
	// The item's workspace is Ready at the old revision.
	ws := &factoryv1.Workspace{
		ObjectMeta: metav1.ObjectMeta{Name: "prs-887-repo-a", Namespace: "default"},
		Spec:       factoryv1.WorkspaceSpec{WorkItemRef: factoryv1.LocalRef{Name: "prs-887"}, RepositoryRef: factoryv1.LocalRef{Name: "repo-a"}, BaseRef: revA},
	}
	if err := rig.c.Create(context.Background(), ws); err != nil {
		t.Fatal(err)
	}
	ws.Status = factoryv1.WorkspaceStatus{Phase: factoryv1.WorkspaceReady, BaseCommit: revA, Path: "/tmp/ws"}
	if err := rig.c.Status().Update(context.Background(), ws); err != nil {
		t.Fatal(err)
	}
	rig.drive(atVerdict)

	base := uiServer(t, &ui.Handler{Client: rig.c, Namespace: "default",
		Rebaser: &restart.Rebaser{Client: rig.c, Refresher: source.RebaseRefresher{Syncer: syncer}}})
	path := "/api/v1/workitems/prs-887/rebase"
	if code, _ := uiPostJSON(t, base, path, `{}`); code != http.StatusConflict {
		t.Fatalf("no upstream = %d, want 409", code)
	}
	f.head = revB
	item = getItem(t, rig.c, "prs-887")
	item.Spec.Upstream = &factoryv1.UpstreamState{Revision: revB}
	if err := rig.c.Update(context.Background(), item); err != nil {
		t.Fatal(err)
	}
	// A publication of the old review still being delivered blocks the re-review.
	msg := &factoryv1.OutboxMessage{
		ObjectMeta: metav1.ObjectMeta{Name: "prs-887-publish", Namespace: "default", OwnerReferences: []metav1.OwnerReference{{
			APIVersion: factoryv1.GroupVersion.String(), Kind: "WorkItem", Name: "prs-887", UID: item.UID}}},
		Spec: factoryv1.OutboxMessageSpec{Action: "publish-pr-review", ExternalID: "887"},
	}
	if err := rig.c.Create(context.Background(), msg); err != nil {
		t.Fatal(err)
	}
	if code, out := uiPostJSON(t, base, path, `{}`); code != http.StatusConflict || !strings.Contains(string(out), "still being delivered") {
		t.Fatalf("while publishing = %d %s", code, out)
	}
	msg.Status.Phase = factoryv1.OutboxDelivered
	if err := rig.c.Status().Update(context.Background(), msg); err != nil {
		t.Fatal(err)
	}
	code, out := uiPostJSON(t, base, path, `{}`)
	if code != http.StatusOK {
		t.Fatalf("rebase = %d %s", code, out)
	}
	got := getItem(t, rig.c, "prs-887")
	if got.Spec.Revision != revB || got.Spec.Restart == nil || got.Spec.Restart.Stage != "" {
		t.Fatalf("spec = revision %q restart %+v", got.Spec.Revision, got.Spec.Restart)
	}
	if code, _ := uiPostJSON(t, base, path, `{}`); code != http.StatusConflict {
		t.Fatalf("already at latest = %d, want 409", code)
	}

	// The engine restarts from the first stage and re-prepares the workspace at the new revision.
	key := types.NamespacedName{Name: "prs-887", Namespace: "default"}
	for i := 0; i < 4; i++ {
		if _, err := rig.wi.Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
			t.Fatal(err)
		}
	}
	got = getItem(t, rig.c, "prs-887")
	if got.Status.Stage != "analyze" || got.Status.RestartHandled != got.Spec.Restart.ID || got.Status.CandidateCommit != "" {
		t.Fatalf("status = %+v", got.Status)
	}
	for _, r := range listAgentRuns(t, rig.c) {
		if !factoryv1.IsSuperseded(r.Labels) {
			t.Fatalf("run %s of the old revision is live", r.Name)
		}
	}
	var fresh factoryv1.Workspace
	if err := rig.c.Get(context.Background(), types.NamespacedName{Namespace: "default", Name: "prs-887-repo-a"}, &fresh); err != nil {
		t.Fatal(err)
	}
	if fresh.Spec.BaseRef != revB || fresh.Status.Phase == factoryv1.WorkspaceReady {
		t.Fatalf("workspace = baseRef %q phase %q, want a fresh one at %s", fresh.Spec.BaseRef, fresh.Status.Phase, revB)
	}
}
