// Acceptance tests for C31 — re-review at latest fetches the head first (ADR-0186, amends ADR-0141 §3).
// Registry: acceptance/criteria.yaml (ADR-0100).
package acceptance

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/restart"
	"github.com/ron96g/beltwise/controlplane/internal/source"
	"github.com/ron96g/beltwise/controlplane/internal/transcript"
	"github.com/ron96g/beltwise/controlplane/internal/ui"
)

// revC is a head newer than revB, reported only by the source (never recorded in spec.upstream beforehand).
const revC = "c0ffee0000000000000000000000000000000000"

func c31PRItem(name string) *factoryv1.WorkItem {
	return &factoryv1.WorkItem{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"},
		Spec: factoryv1.WorkItemSpec{
			Title:       "feat: listeners",
			SourceRef:   factoryv1.LocalRef{Name: "prs"},
			ExternalRef: &factoryv1.ExternalRef{ID: "887", URL: "https://github.com/o/r/pull/887"},
			Revision:    revA,
			Upstream:    &factoryv1.UpstreamState{Revision: revB},
		},
	}
}

// c31Rig wires a synced pull-request item to a stub connector whose head is head and to the console's Rebaser over
// the same per-item refresh the Refresh from source button uses (source.RebaseRefresher).
func c31Rig(t *testing.T, head string, objs ...client.Object) (client.Client, *prFetcher, *restart.Rebaser, string) {
	t.Helper()
	c := testClient(t, testScheme(t), objs...)
	f := &prFetcher{head: head, updated: time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)}
	syncer := prSyncer(c, f)
	reb := &restart.Rebaser{Client: c, Refresher: source.RebaseRefresher{Syncer: syncer}}
	base := uiServer(t, &ui.Handler{Client: c, Recorder: transcript.NewMemory(), Namespace: "default", Rebaser: reb})
	return c, f, reb, base
}

// c31LaggingClient simulates a lagging manager cache: every WorkItem Get returns the snapshot taken before the
// refresh wrote, with its stale resourceVersion (ADR-0186 §1). Writes go to the live client.
type c31LaggingClient struct {
	client.Client
	stale *factoryv1.WorkItem
}

func (c c31LaggingClient) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	if wi, ok := obj.(*factoryv1.WorkItem); ok && key.Namespace == c.stale.Namespace && key.Name == c.stale.Name {
		c.stale.DeepCopyInto(wi)
		return nil
	}
	return c.Client.Get(ctx, key, obj, opts...)
}

// AC-C31-1: re-review at latest fetches the source's current head before re-pinning and patches from the WorkItem
// the refresh wrote (its fresh resourceVersion), so a lagging cached read never yields a stale re-pin or a false
// conflict: with the stored upstream stale at revB (or equal to the pinned revA) and the source reporting revC, the
// route pins revC and requests the restart in one optimistic-locked patch and the response names the fresh head.
// A client-supplied revision is ignored.
func TestAC_C31_1_FetchesFreshHeadBeforeRePinning(t *testing.T) {
	cases := []struct {
		name     string
		upstream string
	}{
		{"stale stored upstream", revB},
		{"stored upstream equals pinned head", revA},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			item := c31PRItem("prs-887")
			item.Spec.Upstream = &factoryv1.UpstreamState{Revision: tc.upstream}
			c := testClient(t, testScheme(t), item)
			stale := getItem(t, c, "prs-887")
			f := &prFetcher{head: revC, updated: time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)}
			syncer := prSyncer(c, f)
			rebaser := &restart.Rebaser{
				Client:    c31LaggingClient{Client: c, stale: stale},
				Refresher: source.RebaseRefresher{Syncer: syncer},
			}
			base := uiServer(t, &ui.Handler{Client: c, Recorder: transcript.NewMemory(), Namespace: "default", Rebaser: rebaser})
			code, out := uiPostJSON(t, base, "/api/v1/workitems/prs-887/rebase", `{"revision":"`+revB+`"}`)
			if code != http.StatusOK {
				t.Fatalf("rebase = %d %s", code, out)
			}
			var res ui.RebaseResult
			if err := json.Unmarshal(out, &res); err != nil {
				t.Fatalf("decode: %v: %s", err, out)
			}
			if res.From != revA || res.To != revC || res.Restart == "" {
				t.Fatalf("result = %+v, want from %s to %s with a restart id", res, revA, revC)
			}
			if f.gets != 1 {
				t.Fatalf("source fetches = %d, want 1", f.gets)
			}
			got := getItem(t, c, "prs-887")
			if got.Spec.Revision != revC {
				t.Fatalf("pinned revision = %q, want the freshly fetched %s", got.Spec.Revision, revC)
			}
			if got.Spec.Restart == nil || got.Spec.Restart.ID != res.Restart || got.Spec.Restart.Stage != "" {
				t.Fatalf("restart = %+v, want %q from the first stage", got.Spec.Restart, res.Restart)
			}
			if got.Spec.Upstream == nil || got.Spec.Upstream.Revision != revC || got.Spec.Upstream.ObservedAt == nil {
				t.Fatalf("upstream = %+v, want the fetched %s with observedAt", got.Spec.Upstream, revC)
			}
		})
	}
}

// AC-C31-2: the preconditions are checked before any fetch and a refused request changes nothing: unknown item 404,
// no source (manual item) 409, publication in flight 409 — no fetch, no revision move, no restart request.
func TestAC_C31_2_PreconditionsRefuseBeforeAnyFetch(t *testing.T) {
	t.Run("unknown item", func(t *testing.T) {
		_, f, _, base := c31Rig(t, revC, c31PRItem("prs-887"))
		if code, _ := uiPostJSON(t, base, "/api/v1/workitems/nope/rebase", `{}`); code != http.StatusNotFound {
			t.Fatalf("unknown item = %d, want 404", code)
		}
		if f.gets != 0 {
			t.Fatalf("fetched %d times for an unknown item", f.gets)
		}
	})
	t.Run("no source", func(t *testing.T) {
		manual := &factoryv1.WorkItem{
			ObjectMeta: metav1.ObjectMeta{Name: "manual-1", Namespace: "default"},
			Spec:       factoryv1.WorkItemSpec{Title: "manual", SourceRef: factoryv1.LocalRef{Name: "manual"}},
		}
		c, f, _, base := c31Rig(t, revC, manual)
		if code, _ := uiPostJSON(t, base, "/api/v1/workitems/manual-1/rebase", `{}`); code != http.StatusConflict {
			t.Fatalf("manual item = %d, want 409", code)
		}
		if f.gets != 0 {
			t.Fatalf("fetched %d times for a manual item", f.gets)
		}
		got := getItem(t, c, "manual-1")
		if got.Spec.Revision != "" || got.Spec.Restart != nil {
			t.Fatalf("manual item changed: revision %q restart %+v", got.Spec.Revision, got.Spec.Restart)
		}
	})
	t.Run("publication in flight", func(t *testing.T) {
		item := c31PRItem("prs-887")
		c, f, _, base := c31Rig(t, revC, item)
		got := getItem(t, c, "prs-887")
		msg := &factoryv1.OutboxMessage{
			ObjectMeta: metav1.ObjectMeta{Name: "prs-887-publish", Namespace: "default", OwnerReferences: []metav1.OwnerReference{{
				APIVersion: factoryv1.GroupVersion.String(), Kind: "WorkItem", Name: "prs-887", UID: got.UID}}},
			Spec: factoryv1.OutboxMessageSpec{Action: "publish-pr-review", ExternalID: "887"},
		}
		if err := c.Create(context.Background(), msg); err != nil {
			t.Fatal(err)
		}
		code, out := uiPostJSON(t, base, "/api/v1/workitems/prs-887/rebase", `{}`)
		if code != http.StatusConflict || !strings.Contains(string(out), "still being delivered") {
			t.Fatalf("while publishing = %d %s", code, out)
		}
		if f.gets != 0 {
			t.Fatalf("fetched %d times while a publication was in flight", f.gets)
		}
		after := getItem(t, c, "prs-887")
		if after.Spec.Revision != revA || after.Spec.Restart != nil {
			t.Fatalf("refused request changed the item: revision %q restart %+v", after.Spec.Revision, after.Spec.Restart)
		}
		if after.Spec.Upstream == nil || after.Spec.Upstream.Revision != revB {
			t.Fatalf("refused request refreshed upstream: %+v", after.Spec.Upstream)
		}
	})
}

// AC-C31-3: a failed source fetch fails closed with 502 and the connector's readable error, never falling back to the
// stored upstream revision; without a refresh port the route is 503 and changes nothing.
func TestAC_C31_3_FetchFailureFailsClosed(t *testing.T) {
	t.Run("connector error", func(t *testing.T) {
		c, f, _, base := c31Rig(t, revC, c31PRItem("prs-887"))
		f.err = errors.New("forge returned 401 unauthorized: bad credentials")
		code, out := uiPostJSON(t, base, "/api/v1/workitems/prs-887/rebase", `{}`)
		if code != http.StatusBadGateway {
			t.Fatalf("failed fetch = %d %s, want 502", code, out)
		}
		if !strings.Contains(string(out), "forge returned 401 unauthorized") {
			t.Fatalf("error lost the connector's text: %s", out)
		}
		if f.gets != 1 {
			t.Fatalf("source fetches = %d, want 1", f.gets)
		}
		got := getItem(t, c, "prs-887")
		if got.Spec.Revision != revA || got.Spec.Restart != nil {
			t.Fatalf("failed fetch re-pinned: revision %q restart %+v", got.Spec.Revision, got.Spec.Restart)
		}
		if got.Spec.Upstream == nil || got.Spec.Upstream.Revision != revB {
			t.Fatalf("failed fetch changed upstream: %+v", got.Spec.Upstream)
		}
	})
	t.Run("no refresh port", func(t *testing.T) {
		c := testClient(t, testScheme(t), c31PRItem("prs-887"))
		base := uiServer(t, &ui.Handler{Client: c, Recorder: transcript.NewMemory(), Namespace: "default",
			Rebaser: &restart.Rebaser{Client: c}})
		code, out := uiPostJSON(t, base, "/api/v1/workitems/prs-887/rebase", `{}`)
		if code != http.StatusServiceUnavailable {
			t.Fatalf("no refresh port = %d %s, want 503", code, out)
		}
		if !strings.Contains(strings.ToLower(string(out)), "unavailable") {
			t.Fatalf("body = %s", out)
		}
		got := getItem(t, c, "prs-887")
		if got.Spec.Revision != revA || got.Spec.Restart != nil {
			t.Fatalf("missing port re-pinned: revision %q restart %+v", got.Spec.Revision, got.Spec.Restart)
		}
		if got.Spec.Upstream == nil || got.Spec.Upstream.Revision != revB {
			t.Fatalf("missing port changed upstream: %+v", got.Spec.Upstream)
		}
	})
}

// AC-C31-4: when the source still reports the pinned revision, re-review is refused 409 "already at the latest
// revision", nothing is re-pinned, and the refresh still recorded the current head and a newer observedAt.
func TestAC_C31_4_AlreadyAtLatestStillRecordsRefresh(t *testing.T) {
	item := c31PRItem("prs-887")
	old := metav1.NewTime(time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC))
	item.Spec.Upstream = &factoryv1.UpstreamState{Revision: revB, ObservedAt: &old}
	c, f, _, base := c31Rig(t, revA, item)
	code, out := uiPostJSON(t, base, "/api/v1/workitems/prs-887/rebase", `{}`)
	if code != http.StatusConflict || !strings.Contains(string(out), "already at the latest revision") {
		t.Fatalf("already latest = %d %s, want 409", code, out)
	}
	if f.gets != 1 {
		t.Fatalf("source fetches = %d, want 1", f.gets)
	}
	got := getItem(t, c, "prs-887")
	if got.Spec.Revision != revA || got.Spec.Restart != nil {
		t.Fatalf("already latest re-pinned: revision %q restart %+v", got.Spec.Revision, got.Spec.Restart)
	}
	if got.Spec.Upstream == nil || got.Spec.Upstream.Revision != revA ||
		got.Spec.Upstream.ObservedAt == nil || !got.Spec.Upstream.ObservedAt.After(old.Time) {
		t.Fatalf("refresh did not record the current head and observedAt: %+v", got.Spec.Upstream)
	}
	// The item is no longer outdated (the banner disappears).
	code, body := uiGet(t, base, "/api/v1/workitems/prs-887")
	if code != http.StatusOK {
		t.Fatalf("detail = %d %s", code, body)
	}
	var d ui.ItemDetail
	if err := json.Unmarshal(body, &d); err != nil {
		t.Fatalf("detail decode: %v", err)
	}
	if d.Item.Outdated {
		t.Fatalf("item still outdated after the refresh: %+v", d.Item)
	}
}

// c31ConflictClient fails every WorkItem patch with a Kubernetes Conflict, simulating a concurrent change between the
// refresh and the re-pin patch.
type c31ConflictClient struct{ client.Client }

func (c c31ConflictClient) Patch(ctx context.Context, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
	if _, ok := obj.(*factoryv1.WorkItem); ok {
		return apierrors.NewConflict(schema.GroupResource{Group: factoryv1.GroupVersion.Group, Resource: "workitems"},
			obj.GetName(), errors.New("concurrent change"))
	}
	return c.Client.Patch(ctx, obj, patch, opts...)
}

// AC-C31-5: a concurrent change between the refresh and the re-pin patch returns 409 "reload and retry" and does not
// re-pin spec.revision; the refresh's update to spec.upstream remains.
func TestAC_C31_5_ConcurrentChangeRefusesTheRePin(t *testing.T) {
	plain := testClient(t, testScheme(t), c31PRItem("prs-887"))
	f := &prFetcher{head: revC, updated: time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)}
	syncer := prSyncer(plain, f)
	reb := &restart.Rebaser{Client: c31ConflictClient{Client: plain}, Refresher: source.RebaseRefresher{Syncer: syncer}}
	base := uiServer(t, &ui.Handler{Client: plain, Recorder: transcript.NewMemory(), Namespace: "default", Rebaser: reb})
	code, out := uiPostJSON(t, base, "/api/v1/workitems/prs-887/rebase", `{}`)
	if code != http.StatusConflict || !strings.Contains(string(out), "reload and retry") {
		t.Fatalf("conflict = %d %s, want 409", code, out)
	}
	if f.gets != 1 {
		t.Fatalf("source fetches = %d, want 1", f.gets)
	}
	got := getItem(t, plain, "prs-887")
	if got.Spec.Revision != revA || got.Spec.Restart != nil {
		t.Fatalf("conflict re-pinned: revision %q restart %+v", got.Spec.Revision, got.Spec.Restart)
	}
	if got.Spec.Upstream == nil || got.Spec.Upstream.Revision != revC {
		t.Fatalf("refresh write lost on conflict: %+v", got.Spec.Upstream)
	}
}

// c31ListFetcher is a connector with a Fetcher but no ItemGetter, exercising the source-fetch fallback.
type c31ListFetcher struct {
	items   []source.Item
	fetches int
}

func (f *c31ListFetcher) Fetch(context.Context, source.Source) ([]source.Item, error) {
	f.fetches++
	return f.items, nil
}

func c31FallbackItem(name string) *factoryv1.WorkItem {
	item := c31PRItem(name)
	item.Spec.SourceRef = factoryv1.LocalRef{Name: "prs-list"}
	return item
}

func c31ListSyncer(c client.Client, f source.Fetcher) *source.Syncer {
	reg := source.NewRegistry()
	reg.Register("stub-list", f, nil)
	return &source.Syncer{Client: c, Namespace: "default", Connectors: reg, Sources: &source.MemoryResolver{Sources: map[string]source.Source{
		"prs-list": {Name: "prs-list", Type: "stub-list"},
	}}}
}

// AC-C31-7: without an ItemGetter the refresh fetches the source's items for this item: a listed item is refreshed
// and re-pinned at its fetched head, and a source that no longer lists the item fails closed as an upstream failure
// instead of leaving the stored upstream revision to be re-pinned.
func TestAC_C31_7_SourceFallbackRefreshesOrFailsClosed(t *testing.T) {
	t.Run("unlisted item fails closed", func(t *testing.T) {
		c := testClient(t, testScheme(t), c31FallbackItem("prs-list-887"))
		f := &c31ListFetcher{} // the fetch succeeds but lists nothing
		syncer := c31ListSyncer(c, f)
		base := uiServer(t, &ui.Handler{Client: c, Recorder: transcript.NewMemory(), Namespace: "default",
			Rebaser: &restart.Rebaser{Client: c, Refresher: source.RebaseRefresher{Syncer: syncer}}})
		code, out := uiPostJSON(t, base, "/api/v1/workitems/prs-list-887/rebase", `{}`)
		if code != http.StatusBadGateway || !strings.Contains(string(out), "no longer lists") {
			t.Fatalf("unlisted item = %d %s, want 502 naming the unlisted source item", code, out)
		}
		if f.fetches != 1 {
			t.Fatalf("source fetches = %d, want 1", f.fetches)
		}
		got := getItem(t, c, "prs-list-887")
		if got.Spec.Revision != revA || got.Spec.Restart != nil {
			t.Fatalf("unlisted item re-pinned: revision %q restart %+v", got.Spec.Revision, got.Spec.Restart)
		}
		if got.Spec.Upstream == nil || got.Spec.Upstream.Revision != revB {
			t.Fatalf("unlisted item upstream changed: %+v", got.Spec.Upstream)
		}
	})
	t.Run("listed item is refreshed", func(t *testing.T) {
		c := testClient(t, testScheme(t), c31FallbackItem("prs-list-887"))
		f := &c31ListFetcher{items: []source.Item{{
			ExternalID: "887", Title: "feat: listeners", Description: "body", URL: "https://github.com/o/r/pull/887",
			Revision: revC, UpdatedAt: time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC),
		}}}
		syncer := c31ListSyncer(c, f)
		base := uiServer(t, &ui.Handler{Client: c, Recorder: transcript.NewMemory(), Namespace: "default",
			Rebaser: &restart.Rebaser{Client: c, Refresher: source.RebaseRefresher{Syncer: syncer}}})
		code, out := uiPostJSON(t, base, "/api/v1/workitems/prs-list-887/rebase", `{}`)
		if code != http.StatusOK {
			t.Fatalf("listed item = %d %s", code, out)
		}
		var res ui.RebaseResult
		if err := json.Unmarshal(out, &res); err != nil {
			t.Fatalf("decode: %v", err)
		}
		got := getItem(t, c, "prs-list-887")
		if res.To != revC || got.Spec.Revision != revC || got.Spec.Restart == nil {
			t.Fatalf("result %+v, spec revision %q restart %+v", res, got.Spec.Revision, got.Spec.Restart)
		}
	})
}

// c31ConflictUpdateClient makes the syncer's own WorkItem update fail with a Kubernetes Conflict (stale cache).
type c31ConflictUpdateClient struct{ client.Client }

func (c c31ConflictUpdateClient) Update(ctx context.Context, obj client.Object, opts ...client.UpdateOption) error {
	if _, ok := obj.(*factoryv1.WorkItem); ok {
		return apierrors.NewConflict(schema.GroupResource{Group: factoryv1.GroupVersion.Group, Resource: "workitems"},
			obj.GetName(), errors.New("stale resourceVersion"))
	}
	return c.Client.Update(ctx, obj, opts...)
}

// c31NotFoundGetClient makes the syncer's WorkItem read fail with NotFound (the item disappeared mid-request).
type c31NotFoundGetClient struct{ client.Client }

func (c c31NotFoundGetClient) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	if _, ok := obj.(*factoryv1.WorkItem); ok {
		return apierrors.NewNotFound(schema.GroupResource{Group: factoryv1.GroupVersion.Group, Resource: "workitems"}, key.Name)
	}
	return c.Client.Get(ctx, key, obj, opts...)
}

// c31DeleteOnFetchFetcher deletes the WorkItem during the item fetch, after Refresh's first read.
type c31DeleteOnFetchFetcher struct {
	c    client.Client
	name string
	head string
}

func (f *c31DeleteOnFetchFetcher) item() source.Item {
	return source.Item{ExternalID: "887", Title: "feat: listeners", Description: "body", URL: "https://github.com/o/r/pull/887",
		Revision: f.head, UpdatedAt: time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)}
}
func (f *c31DeleteOnFetchFetcher) Fetch(context.Context, source.Source) ([]source.Item, error) {
	return []source.Item{f.item()}, nil
}
func (f *c31DeleteOnFetchFetcher) Get(ctx context.Context, _ source.Source, _ string) (source.Item, error) {
	var wi factoryv1.WorkItem
	if err := f.c.Get(ctx, client.ObjectKey{Namespace: "default", Name: f.name}, &wi); err != nil {
		return source.Item{}, err
	}
	if err := f.c.Delete(ctx, &wi); err != nil {
		return source.Item{}, err
	}
	return f.item(), nil
}

// c31MissingSourceResolver simulates a deleted Source definition: resolution fails with a Kubernetes NotFound.
type c31MissingSourceResolver struct{}

func (c31MissingSourceResolver) Resolve(context.Context, string) (source.Source, error) {
	return source.Source{}, apierrors.NewNotFound(schema.GroupResource{Group: "factory.ai-dlc.io", Resource: "sources"}, "prs")
}

// AC-C31-8: errors from the refresh are classified explicitly — a write conflict is 409, an item deleted during the
// request is 404 (and never recreated), a deleted Source is a 502 upstream failure (never a missing WorkItem), and
// nothing is re-pinned.
func TestAC_C31_8_RefreshErrorMapping(t *testing.T) {
	t.Run("write conflict is 409", func(t *testing.T) {
		c := testClient(t, testScheme(t), c31PRItem("prs-887"))
		f := &prFetcher{head: revC, updated: time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)}
		syncer := prSyncer(c31ConflictUpdateClient{Client: c}, f)
		base := uiServer(t, &ui.Handler{Client: c, Recorder: transcript.NewMemory(), Namespace: "default",
			Rebaser: &restart.Rebaser{Client: c, Refresher: source.RebaseRefresher{Syncer: syncer}}})
		code, out := uiPostJSON(t, base, "/api/v1/workitems/prs-887/rebase", `{}`)
		if code != http.StatusConflict || !strings.Contains(string(out), "changed concurrently") ||
			strings.Contains(string(out), "upstream error") {
			t.Fatalf("write conflict = %d %s, want 409 without an upstream error", code, out)
		}
		got := getItem(t, c, "prs-887")
		if got.Spec.Revision != revA || got.Spec.Restart != nil ||
			got.Spec.Upstream == nil || got.Spec.Upstream.Revision != revB {
			t.Fatalf("write conflict changed the item: revision %q restart %+v upstream %+v",
				got.Spec.Revision, got.Spec.Restart, got.Spec.Upstream)
		}
	})
	t.Run("item not found mid-request is 404", func(t *testing.T) {
		c := testClient(t, testScheme(t), c31PRItem("prs-887"))
		f := &prFetcher{head: revC, updated: time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)}
		syncer := prSyncer(c31NotFoundGetClient{Client: c}, f)
		base := uiServer(t, &ui.Handler{Client: c, Recorder: transcript.NewMemory(), Namespace: "default",
			Rebaser: &restart.Rebaser{Client: c, Refresher: source.RebaseRefresher{Syncer: syncer}}})
		code, out := uiPostJSON(t, base, "/api/v1/workitems/prs-887/rebase", `{}`)
		if code != http.StatusNotFound || !strings.Contains(string(out), "prs-887") ||
			strings.Contains(string(out), "upstream error") {
			t.Fatalf("mid-request not found = %d %s, want 404 without an upstream error", code, out)
		}
		got := getItem(t, c, "prs-887")
		if got.Spec.Revision != revA || got.Spec.Restart != nil ||
			got.Spec.Upstream == nil || got.Spec.Upstream.Revision != revB {
			t.Fatalf("mid-request not found changed the item: revision %q restart %+v upstream %+v",
				got.Spec.Revision, got.Spec.Restart, got.Spec.Upstream)
		}
	})
	t.Run("item deleted during the fetch is 404 and not recreated", func(t *testing.T) {
		c := testClient(t, testScheme(t), c31PRItem("prs-887"))
		reg := source.NewRegistry()
		reg.Register("stub-pr", &c31DeleteOnFetchFetcher{c: c, name: "prs-887", head: revC}, nil)
		syncer := &source.Syncer{Client: c, Namespace: "default", Connectors: reg, Sources: &source.MemoryResolver{Sources: map[string]source.Source{
			"prs": {Name: "prs", Type: "stub-pr", Defaults: source.Defaults{WorkflowRef: "steps-wf"}},
		}}}
		base := uiServer(t, &ui.Handler{Client: c, Recorder: transcript.NewMemory(), Namespace: "default",
			Rebaser: &restart.Rebaser{Client: c, Refresher: source.RebaseRefresher{Syncer: syncer}}})
		code, out := uiPostJSON(t, base, "/api/v1/workitems/prs-887/rebase", `{}`)
		if code != http.StatusNotFound {
			t.Fatalf("deleted during fetch = %d %s, want 404", code, out)
		}
		var got factoryv1.WorkItem
		err := c.Get(context.Background(), client.ObjectKey{Namespace: "default", Name: "prs-887"}, &got)
		if !apierrors.IsNotFound(err) {
			t.Fatalf("deleted item recreated: err %v spec revision %q upstream %+v", err, got.Spec.Revision, got.Spec.Upstream)
		}
	})
	t.Run("deleted source is 502, not a missing item", func(t *testing.T) {
		c := testClient(t, testScheme(t), c31PRItem("prs-887"))
		f := &prFetcher{head: revC, updated: time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)}
		reg := source.NewRegistry()
		reg.Register("stub-pr", f, nil)
		syncer := &source.Syncer{Client: c, Namespace: "default", Connectors: reg, Sources: c31MissingSourceResolver{}}
		base := uiServer(t, &ui.Handler{Client: c, Recorder: transcript.NewMemory(), Namespace: "default",
			Rebaser: &restart.Rebaser{Client: c, Refresher: source.RebaseRefresher{Syncer: syncer}}})
		code, out := uiPostJSON(t, base, "/api/v1/workitems/prs-887/rebase", `{}`)
		if code != http.StatusBadGateway || !strings.Contains(string(out), "source could not be resolved") ||
			strings.Contains(string(out), "work item") {
			t.Fatalf("deleted source = %d %s, want 502 naming the source resolution failure", code, out)
		}
		if f.gets != 0 {
			t.Fatalf("source fetches = %d, want 0", f.gets)
		}
		got := getItem(t, c, "prs-887")
		if got.Spec.Revision != revA || got.Spec.Restart != nil ||
			got.Spec.Upstream == nil || got.Spec.Upstream.Revision != revB {
			t.Fatalf("deleted source changed the item: revision %q restart %+v upstream %+v",
				got.Spec.Revision, got.Spec.Restart, got.Spec.Upstream)
		}
	})
}

type c31FailingRefresher struct{ err error }

func (r c31FailingRefresher) Refresh(context.Context, string, string) (*factoryv1.WorkItem, error) {
	return nil, r.err
}

// c31ExpectAutoBackoff asserts the automatic re-review refused with an ErrUpstream failure that makes the manager
// back off, emitted a Warning naming wantMsg, and left the item un-pinned.
func c31ExpectAutoBackoff(t *testing.T, r *c37Rig, wantMsg string) {
	t.Helper()
	res, err := r.auto.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: "item-s"}})
	if !errors.Is(err, ui.ErrUpstream) {
		t.Fatalf("Reconcile error = %v, want an ErrUpstream failure so the manager backs off", err)
	}
	if res.Requeue || res.RequeueAfter != 0 {
		t.Fatalf("result = %+v, want an error (rate-limited backoff), not a fixed requeue", res)
	}
	select {
	case e := <-r.events.Events:
		if !strings.Contains(e, "Warning AutoRebaseFailed") || !strings.Contains(e, wantMsg) {
			t.Fatalf("event = %q, want a Warning naming %q", e, wantMsg)
		}
	default:
		t.Fatal("no Warning event on a failed fetch")
	}
	r.assertNotRebased(t, "fetch failed")
}

// AC-C31-9: in the automatic re-review a failed source fetch emits a Warning event and returns an error (so
// controller-runtime's rate limiter backs the per-item retry off) instead of silently requeueing every 10s, including
// a permanent failure such as an unlisted item or a deleted source; the item is not re-pinned.
func TestAC_C31_9_AutoRebaseFetchFailureWarnsAndBacksOff(t *testing.T) {
	t.Run("forge error", func(t *testing.T) {
		r := newC37Rig(t, true)
		r.auto.Rebaser = &restart.Rebaser{
			Client:    r.c,
			Refresher: c31FailingRefresher{err: errors.New("forge returned 503 service unavailable")},
		}
		c31ExpectAutoBackoff(t, r, "forge returned 503")
	})
	t.Run("unlisted item does not poll every 10s", func(t *testing.T) {
		r := newC37Rig(t, true)
		item := getItem(t, r.c, "item-s")
		item.Spec.SourceRef = factoryv1.LocalRef{Name: "prs-list"}
		if err := r.c.Update(context.Background(), item); err != nil {
			t.Fatal(err)
		}
		r.auto.Rebaser = &restart.Rebaser{
			Client:    r.c,
			Refresher: source.RebaseRefresher{Syncer: c31ListSyncer(r.c, &c31ListFetcher{})},
		}
		c31ExpectAutoBackoff(t, r, "no longer lists")
	})
	t.Run("deleted source does not poll every 10s", func(t *testing.T) {
		r := newC37Rig(t, true)
		reg := source.NewRegistry()
		reg.Register("stub-pr", &prFetcher{head: revC}, nil)
		syncer := &source.Syncer{Client: r.c, Namespace: "default", Connectors: reg, Sources: c31MissingSourceResolver{}}
		r.auto.Rebaser = &restart.Rebaser{
			Client:    r.c,
			Refresher: source.RebaseRefresher{Syncer: syncer},
		}
		c31ExpectAutoBackoff(t, r, "source could not be resolved")
	})
}

// AC-C31-6: the automatic re-review (RebaseTo) shares the server-side fetch: it refreshes first and re-pins only
// while the fresh head still equals the revision decided; a source that moved on is refused and nothing is re-pinned.
func TestAC_C31_6_AutomaticReReviewSharesTheFetch(t *testing.T) {
	t.Run("source still at the decided head", func(t *testing.T) {
		c, f, reb, _ := c31Rig(t, revB, c31PRItem("prs-887"))
		id := "rebase-" + revB[:7]
		reason := "re-reviewing at " + revB[:7] + ": the pull request moved"
		if err := reb.RebaseTo(context.Background(), "default", "prs-887", revB, id, reason); err != nil {
			t.Fatalf("RebaseTo: %v", err)
		}
		if f.gets != 1 {
			t.Fatalf("source fetches = %d, want 1", f.gets)
		}
		got := getItem(t, c, "prs-887")
		if got.Spec.Revision != revB || got.Spec.Restart == nil || got.Spec.Restart.ID != id || got.Spec.Restart.Reason != reason {
			t.Fatalf("spec = revision %q restart %+v", got.Spec.Revision, got.Spec.Restart)
		}
	})
	t.Run("source moved on since decided", func(t *testing.T) {
		c, f, reb, _ := c31Rig(t, revC, c31PRItem("prs-887"))
		err := reb.RebaseTo(context.Background(), "default", "prs-887", revB, "rebase-"+revB[:7], "re-reviewing")
		if !errors.Is(err, ui.ErrConflict) || !strings.Contains(err.Error(), "moved on") {
			t.Fatalf("RebaseTo = %v, want a conflict naming the moved source", err)
		}
		if f.gets != 1 {
			t.Fatalf("source fetches = %d, want 1", f.gets)
		}
		got := getItem(t, c, "prs-887")
		if got.Spec.Revision != revA || got.Spec.Restart != nil {
			t.Fatalf("moved source re-pinned: revision %q restart %+v", got.Spec.Revision, got.Spec.Restart)
		}
		if got.Spec.Upstream == nil || got.Spec.Upstream.Revision != revC {
			t.Fatalf("refresh did not record the fresh head: %+v", got.Spec.Upstream)
		}
	})
}
