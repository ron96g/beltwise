package source

import (
	"context"
	"testing"

	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	factoryv1alpha1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
)

// fakeFetcher returns a scripted list of items.
type fakeFetcher struct{ items []Item }

func (f *fakeFetcher) Fetch(context.Context, Source) ([]Item, error) { return f.items, nil }

func TestSyncerIsIdempotentAndUpdatesChanges(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = clientgoscheme.AddToScheme(scheme)
	_ = factoryv1alpha1.AddToScheme(scheme)

	fetcher := &fakeFetcher{items: []Item{
		{ExternalID: "1", Title: "first", Description: "one", URL: "https://gh/1"},
		{ExternalID: "2", Title: "second", Description: "two"},
	}}
	sources := &MemoryResolver{Sources: map[string]Source{
		"github-issues": {
			Name: "github-issues", Type: "github",
			Sync:     Sync{Bidirectional: true},
			Defaults: Defaults{WorkflowRef: "factory-plan", RepositoryRefs: []string{"software-factory"}},
		},
	}}
	reg := NewRegistry()
	reg.Register("github", fetcher, nil)

	c := fake.NewClientBuilder().WithScheme(scheme).Build()
	s := &Syncer{Client: c, Sources: sources, Connectors: reg}

	created, updated, err := s.Sync(context.Background(), "github-issues")
	if err != nil {
		t.Fatalf("first sync: %v", err)
	}
	if created != 2 || updated != 0 {
		t.Fatalf("first sync: created=%d updated=%d, want 2/0", created, updated)
	}

	var item factoryv1alpha1.WorkItem
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: "default", Name: "github-issues-1"}, &item); err != nil {
		t.Fatal(err)
	}
	if item.Spec.ExternalRef == nil || item.Spec.ExternalRef.ID != "1" || item.Spec.ExternalRef.URL != "https://gh/1" {
		t.Fatalf("externalRef = %+v", item.Spec.ExternalRef)
	}
	if item.Spec.SourceRef.Name != "github-issues" {
		t.Fatalf("sourceRef = %+v", item.Spec.SourceRef)
	}
	if item.Spec.WorkflowRef == nil || item.Spec.WorkflowRef.Name != "factory-plan" {
		t.Fatalf("workflowRef = %+v", item.Spec.WorkflowRef)
	}
	if len(item.Spec.RepositoryRefs) != 1 || item.Spec.RepositoryRefs[0].Name != "software-factory" {
		t.Fatalf("repositoryRefs = %+v", item.Spec.RepositoryRefs)
	}

	// A second sync creates no duplicate.
	created, updated, err = s.Sync(context.Background(), "github-issues")
	if err != nil {
		t.Fatalf("second sync: %v", err)
	}
	if created != 0 || updated != 0 {
		t.Fatalf("second sync: created=%d updated=%d, want 0/0", created, updated)
	}
	var list factoryv1alpha1.WorkItemList
	if err := c.List(context.Background(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != 2 {
		t.Fatalf("items = %d, want 2", len(list.Items))
	}

	// A changed item updates the existing WorkItem.
	fetcher.items[0].Title = "first (edited)"
	created, updated, err = s.Sync(context.Background(), "github-issues")
	if err != nil {
		t.Fatalf("changed sync: %v", err)
	}
	if created != 0 || updated != 1 {
		t.Fatalf("changed sync: created=%d updated=%d, want 0/1", created, updated)
	}
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: "default", Name: "github-issues-1"}, &item); err != nil {
		t.Fatal(err)
	}
	if item.Spec.Title != "first (edited)" {
		t.Fatalf("title = %q, want the updated title", item.Spec.Title)
	}
}
