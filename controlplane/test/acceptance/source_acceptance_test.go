// Acceptance tests for source sync (AC-M5-1).
// Registry: acceptance/criteria.yaml (ADR-0100, ADR-0104).
package acceptance

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/source"
)

func listWorkItems(t *testing.T, c client.Client) []factoryv1.WorkItem {
	t.Helper()
	var list factoryv1.WorkItemList
	if err := c.List(context.Background(), &list, client.InNamespace("default")); err != nil {
		t.Fatal(err)
	}
	return list.Items
}

// AC-M5-1: a source sync turns a source's labelled items into WorkItems with an external reference, idempotently
// (re-syncing creates no duplicate).
func TestAC_M5_1_SourceSyncCreatesWorkItemsIdempotently(t *testing.T) {
	var mu sync.Mutex
	issues := `[
		{"number": 1, "title": "first", "body": "one", "html_url": "https://gh/1", "labels": [{"name": "factory"}]},
		{"number": 2, "title": "second", "body": "two", "html_url": "https://gh/2", "labels": [{"name": "factory"}]},
		{"number": 3, "title": "a PR", "body": "", "html_url": "https://gh/3", "labels": [], "pull_request": {"url": "x"}}
	]`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(issues))
	}))
	defer srv.Close()

	scheme := testScheme(t)
	c := testClient(t, scheme)
	sources := &source.MemoryResolver{Sources: map[string]source.Source{
		"github-issues": {
			Name: "github-issues", Type: "github",
			Connection: source.Connection{Repo: "ron96g/software-factory"},
			Sync:       source.Sync{Bidirectional: true, Labels: []string{"factory"}},
			Defaults:   source.Defaults{WorkflowRef: "factory-plan", RepositoryRefs: []string{"repo-a"}},
		},
	}}
	reg := source.NewRegistry()
	gh := &source.GitHub{BaseURL: srv.URL}
	reg.Register("github", gh, gh)
	syncer := &source.Syncer{Client: c, Sources: sources, Connectors: reg}

	created, updated, err := syncer.Sync(context.Background(), "github-issues")
	if err != nil {
		t.Fatalf("sync: %v", err)
	}
	if created != 2 || updated != 0 {
		t.Fatalf("first sync: created=%d updated=%d, want 2/0 (the pull request is skipped)", created, updated)
	}
	items := listWorkItems(t, c)
	if len(items) != 2 {
		t.Fatalf("work items = %d, want 2", len(items))
	}
	for _, it := range items {
		if it.Spec.ExternalRef == nil || it.Spec.ExternalRef.ID == "" {
			t.Fatalf("work item %s has no externalRef: %+v", it.Name, it.Spec)
		}
		if it.Spec.SourceRef.Name != "github-issues" {
			t.Fatalf("work item %s sourceRef = %+v", it.Name, it.Spec.SourceRef)
		}
		if it.Spec.WorkflowRef == nil || it.Spec.WorkflowRef.Name != "factory-plan" {
			t.Fatalf("work item %s workflowRef = %+v", it.Name, it.Spec.WorkflowRef)
		}
		if len(it.Spec.RepositoryRefs) != 1 || it.Spec.RepositoryRefs[0].Name != "repo-a" {
			t.Fatalf("work item %s repositoryRefs = %+v", it.Name, it.Spec.RepositoryRefs)
		}
	}

	// A second sync creates no duplicate.
	created, updated, err = syncer.Sync(context.Background(), "github-issues")
	if err != nil {
		t.Fatalf("second sync: %v", err)
	}
	if created != 0 || updated != 0 {
		t.Fatalf("second sync: created=%d updated=%d, want 0/0", created, updated)
	}
	if got := listWorkItems(t, c); len(got) != 2 {
		t.Fatalf("work items after re-sync = %d, want 2", len(got))
	}

	// A changed issue updates its WorkItem (still no duplicate).
	mu.Lock()
	issues = `[{"number": 1, "title": "first (edited)", "body": "one", "html_url": "https://gh/1", "labels": [{"name": "factory"}]}]`
	mu.Unlock()
	created, updated, err = syncer.Sync(context.Background(), "github-issues")
	if err != nil {
		t.Fatalf("changed sync: %v", err)
	}
	if created != 0 || updated != 1 {
		t.Fatalf("changed sync: created=%d updated=%d, want 0/1", created, updated)
	}
	var got factoryv1.WorkItem
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: "default", Name: "github-issues-1"}, &got); err != nil {
		t.Fatal(err)
	}
	if got.Spec.Title != "first (edited)" {
		t.Fatalf("title = %q, want the edited title", got.Spec.Title)
	}
}
