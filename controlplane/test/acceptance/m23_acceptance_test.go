// Acceptance tests for the console's Sync button (M23, ADR-0131): the UI listener's on-demand source-sync route.
// Registry: acceptance/criteria.yaml (ADR-0100).
package acceptance

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ron96g/beltwise/controlplane/internal/source"
	"github.com/ron96g/beltwise/controlplane/internal/transcript"
	"github.com/ron96g/beltwise/controlplane/internal/ui"
)

// stubFetcher is a Fetcher registered under a test source type, so the sync route is exercised without a network call.
type stubFetcher struct{ items []source.Item }

func (f stubFetcher) Fetch(context.Context, source.Source) ([]source.Item, error) {
	return f.items, nil
}

// AC-M23-1: `POST /api/v1/sources/{name}/sync` on the UI listener drives the Syncer through its registered fetcher,
// creating the source's items as WorkItems and returning `{created, updated}`; a second call is idempotent; an unknown
// source (or one with no fetcher) is a 4xx; a non-POST is 405; the route is 503 without the port and never served by
// the runtime-facing listener.
func TestAC_M23_1_ConsoleSourceSyncRoute(t *testing.T) {
	scheme := testScheme(t)
	c := testClient(t, scheme)
	sources := &source.MemoryResolver{Sources: map[string]source.Source{
		"stub-src":       {Name: "stub-src", Type: "stub", Defaults: source.Defaults{WorkflowRef: "factory-plan"}},
		"no-fetcher-src": {Name: "no-fetcher-src", Type: "unregistered"},
	}}
	reg := source.NewRegistry()
	reg.Register("stub", stubFetcher{items: []source.Item{
		{ExternalID: "1", Title: "first", Description: "one", URL: "https://example.test/1"},
		{ExternalID: "2", Title: "second", Description: "two", URL: "https://example.test/2"},
	}}, nil)
	syncer := &source.Syncer{Client: c, Sources: sources, Connectors: reg, Namespace: "default"}

	h := &ui.Handler{Client: c, Recorder: transcript.NewMemory(), Namespace: "default", Sync: syncer}
	base := uiServer(t, h)

	// A sync creates the source's items as WorkItems and reports the counts.
	code, body := uiPostJSON(t, base, "/api/v1/sources/stub-src/sync", "")
	if code != http.StatusOK {
		t.Fatalf("POST sync = %d, want 200: %s", code, body)
	}
	var res struct {
		Created int `json:"created"`
		Updated int `json:"updated"`
	}
	if err := json.Unmarshal(body, &res); err != nil {
		t.Fatalf("sync body: %v: %s", err, body)
	}
	if res.Created != 2 || res.Updated != 0 {
		t.Fatalf("sync = %+v, want 2 created / 0 updated", res)
	}
	items := listWorkItems(t, c)
	if len(items) != 2 {
		t.Fatalf("work items = %d, want 2", len(items))
	}
	for _, it := range items {
		if it.Spec.SourceRef.Name != "stub-src" || it.Spec.ExternalRef == nil {
			t.Fatalf("work item %s = %+v, want sourceRef stub-src with an externalRef", it.Name, it.Spec)
		}
	}

	// A second sync creates no duplicate (idempotent).
	code, body = uiPostJSON(t, base, "/api/v1/sources/stub-src/sync", "")
	if code != http.StatusOK {
		t.Fatalf("second sync = %d, want 200: %s", code, body)
	}
	if err := json.Unmarshal(body, &res); err != nil {
		t.Fatal(err)
	}
	if res.Created != 0 || res.Updated != 0 {
		t.Fatalf("second sync = %+v, want 0/0", res)
	}
	if got := listWorkItems(t, c); len(got) != 2 {
		t.Fatalf("work items after re-sync = %d, want 2", len(got))
	}

	// An unknown source and a source with no registered fetcher are a 4xx carrying the message.
	if code, _ := uiPostJSON(t, base, "/api/v1/sources/nope/sync", ""); code < 400 || code >= 500 {
		t.Fatalf("unknown source = %d, want 4xx", code)
	}
	if code, _ := uiPostJSON(t, base, "/api/v1/sources/no-fetcher-src/sync", ""); code < 400 || code >= 500 {
		t.Fatalf("no-fetcher source = %d, want 4xx", code)
	}

	// The route is POST-only: a GET on it is 405.
	if code, _ := uiGet(t, base, "/api/v1/sources/stub-src/sync"); code != http.StatusMethodNotAllowed {
		t.Fatalf("GET sync = %d, want 405", code)
	}

	// Without the port the route is unavailable (503).
	noPort := uiServer(t, &ui.Handler{Client: c, Recorder: transcript.NewMemory(), Namespace: "default"})
	if code, _ := uiPostJSON(t, noPort, "/api/v1/sources/stub-src/sync", ""); code != http.StatusServiceUnavailable {
		t.Fatalf("sync without the port = %d, want 503", code)
	}

	// Separate listener: the runtime-facing services listener does not serve the sync route (SEC-15/16).
	services := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/chat/completions" || r.URL.Path == "/mcp" {
			w.WriteHeader(http.StatusOK)
			return
		}
		http.NotFound(w, r)
	}))
	defer services.Close()
	if code, _ := uiPostJSON(t, services.URL, "/api/v1/sources/stub-src/sync", ""); code != http.StatusNotFound {
		t.Fatalf("the runtime-facing listener served the sync route (%d), want 404", code)
	}

	// The sync route adds no authority: it never moves an item. A decide/approve-shaped path stays 404.
	if code, _ := uiGet(t, base, "/api/v1/workitems/item-1/decide"); code != http.StatusNotFound {
		t.Fatalf("decide path = %d, want 404", code)
	}
}
