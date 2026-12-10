// Acceptance tests for the `github-pr` source connector (AC-C7-*).
// Registry: acceptance/criteria.yaml (ADR-0094, ADR-0129 §3).
package acceptance

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ron96g/beltwise/controlplane/internal/source"
)

const githubPRPulls = `[
	{"number": 7, "title": "feat: a", "body": "adds a", "html_url": "https://gh/pull/7",
	 "labels": [{"name": "factory-review"}, {"name": "x"}], "head": {"sha": "aaaa111"}},
	{"number": 8, "title": "chore: b", "body": "", "html_url": "https://gh/pull/8",
	 "labels": [{"name": "x"}], "head": {"sha": "bbbb222"}}
]`

func githubPRSetup(t *testing.T, pulls *string) (*source.Syncer, *source.Registry, func()) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/telekom/controlplane/pulls" || r.URL.Query().Get("state") != "open" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(*pulls))
	}))
	sources := &source.MemoryResolver{Sources: map[string]source.Source{
		"controlplane-pull-requests": {
			Name: "controlplane-pull-requests", Type: "github-pr",
			Connection: source.Connection{Repo: "telekom/controlplane"},
			Sync:       source.Sync{Labels: []string{"factory-review"}, Bidirectional: true},
			Defaults:   source.Defaults{WorkflowRef: "pr-review", RepositoryRefs: []string{"controlplane"}},
		},
	}}
	reg := source.NewRegistry()
	gh := &source.GitHub{BaseURL: srv.URL}
	prs := source.GitHubPullRequests{GitHub: gh}
	reg.Register("github-pr", prs, prs)
	reg.RegisterReviews("github-pr", prs)
	c := testClient(t, testScheme(t))
	return &source.Syncer{Client: c, Sources: sources, Connectors: reg}, reg, srv.Close
}

// AC-C7-1: labelled open pull requests become WorkItems pinned at their head sha with the source's workflow;
// unlabelled pull requests are skipped.
func TestAC_C7_1_LabelledPullRequestsBecomePinnedWorkItems(t *testing.T) {
	pulls := githubPRPulls
	syncer, _, done := githubPRSetup(t, &pulls)
	defer done()

	created, updated, err := syncer.Sync(context.Background(), "controlplane-pull-requests")
	if err != nil {
		t.Fatalf("sync: %v", err)
	}
	if created != 1 || updated != 0 {
		t.Fatalf("created=%d updated=%d, want 1/0 (the unlabelled PR is skipped)", created, updated)
	}
	items := listWorkItems(t, syncer.Client)
	if len(items) != 1 {
		t.Fatalf("work items = %d, want 1", len(items))
	}
	it := items[0]
	if it.Name != "controlplane-pull-requests-7" || it.Spec.Revision != "aaaa111" {
		t.Fatalf("item %s revision = %q, want controlplane-pull-requests-7 @ aaaa111", it.Name, it.Spec.Revision)
	}
	if it.Spec.WorkflowRef == nil || it.Spec.WorkflowRef.Name != "pr-review" {
		t.Fatalf("workflowRef = %+v", it.Spec.WorkflowRef)
	}
	if it.Spec.ExternalRef == nil || it.Spec.ExternalRef.ID != "7" || it.Spec.ExternalRef.URL != "https://gh/pull/7" {
		t.Fatalf("externalRef = %+v", it.Spec.ExternalRef)
	}
	if it.Spec.Title != "feat: a" || it.Spec.Description != "adds a" {
		t.Fatalf("title/description = %q/%q", it.Spec.Title, it.Spec.Description)
	}
}

// AC-C7-2: a re-sync is idempotent, and a new push (a moved head) does not move an existing item's pinned revision.
func TestAC_C7_2_ResyncIsIdempotentAndKeepsThePinnedRevision(t *testing.T) {
	pulls := githubPRPulls
	syncer, _, done := githubPRSetup(t, &pulls)
	defer done()
	ctx := context.Background()
	if _, _, err := syncer.Sync(ctx, "controlplane-pull-requests"); err != nil {
		t.Fatal(err)
	}
	created, updated, err := syncer.Sync(ctx, "controlplane-pull-requests")
	if err != nil || created != 0 || updated != 0 {
		t.Fatalf("re-sync: created=%d updated=%d err=%v, want 0/0", created, updated, err)
	}
	pulls = `[{"number": 7, "title": "feat: a", "body": "adds a", "html_url": "https://gh/pull/7",
		"labels": [{"name": "factory-review"}], "head": {"sha": "cccc333"}}]`
	// The push is observed (spec.upstream, ADR-0141) but never moves the pinned revision.
	if created, updated, err = syncer.Sync(ctx, "controlplane-pull-requests"); err != nil || created != 0 || updated != 1 {
		t.Fatalf("sync after push: created=%d updated=%d err=%v, want 0/1 (the upstream observed)", created, updated, err)
	}
	items := listWorkItems(t, syncer.Client)
	if len(items) != 1 || items[0].Spec.Revision != "aaaa111" || items[0].Spec.Upstream == nil || items[0].Spec.Upstream.Revision != "cccc333" {
		t.Fatalf("items = %d, revision = %q, upstream = %+v, want 1 pinned at aaaa111 observing cccc333", len(items), items[0].Spec.Revision, items[0].Spec.Upstream)
	}
}

// AC-C7-3: the registry resolves a fetcher, a comment publisher and a review publisher for `github-pr`, so the
// pr-review write-back reaches the pull request.
func TestAC_C7_3_RegistryResolvesGithubPRCapabilities(t *testing.T) {
	pulls := githubPRPulls
	_, reg, done := githubPRSetup(t, &pulls)
	defer done()
	if _, ok := reg.Fetcher("github-pr"); !ok {
		t.Fatal("no fetcher for github-pr")
	}
	if _, ok := reg.CommentPublisher("github-pr"); !ok {
		t.Fatal("no comment publisher for github-pr")
	}
	if _, ok := reg.ReviewPublisher("github-pr"); !ok {
		t.Fatal("no review publisher for github-pr")
	}
}
