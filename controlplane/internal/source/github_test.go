package source

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ron96g/beltwise/controlplane/internal/credential"
	"github.com/ron96g/beltwise/controlplane/internal/secret"
)

func TestGitHubFetchSkipsPullRequestsAndFiltersLabels(t *testing.T) {
	var gotPath, gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.String()
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[
			{"number": 1, "title": "first", "body": "one", "html_url": "https://gh/1", "labels": [{"name": "factory"}]},
			{"number": 2, "title": "a PR", "body": "", "html_url": "https://gh/2", "labels": [], "pull_request": {"url": "x"}},
			{"number": 3, "title": "third", "body": "three", "html_url": "https://gh/3", "labels": [{"name": "factory"}, {"name": "urgent"}]}
		]`))
	}))
	defer srv.Close()

	gh := &GitHub{BaseURL: srv.URL, Tokens: credential.NewStatic(secret.Memory{"github-token/token": "s3cr3t"})}
	src := Source{
		Name:       "github-issues",
		Type:       "github",
		Connection: Connection{Repo: "ron96g/software-factory", Credential: credential.FromSecret(secret.Ref{Namespace: "default", Name: "github-token", Key: "token"})},
		Sync:       Sync{Labels: []string{"factory"}},
	}

	items, err := gh.Fetch(context.Background(), src)
	if err != nil {
		t.Fatalf("fetch: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("items = %d, want 2 (the pull request is skipped)", len(items))
	}
	if items[0].ExternalID != "1" || items[0].Title != "first" || items[0].URL != "https://gh/1" {
		t.Fatalf("item 0 = %+v", items[0])
	}
	if items[1].ExternalID != "3" || len(items[1].Labels) != 2 {
		t.Fatalf("item 1 = %+v", items[1])
	}
	if !strings.Contains(gotPath, "/repos/ron96g/software-factory/issues?state=open") || !strings.Contains(gotPath, "labels=factory") {
		t.Fatalf("request path = %q", gotPath)
	}
	if gotAuth != "Bearer s3cr3t" {
		t.Fatalf("authorization = %q, want the bearer token", gotAuth)
	}
}

func TestGitHubPostComment(t *testing.T) {
	var gotBody, gotMethod, gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod, gotPath = r.Method, r.URL.Path
		var payload struct {
			Body string `json:"body"`
		}
		_ = json.NewDecoder(r.Body).Decode(&payload)
		gotBody = payload.Body
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id": 99, "html_url": "https://gh/comment/99"}`))
	}))
	defer srv.Close()

	gh := &GitHub{BaseURL: srv.URL, Tokens: credential.NewStatic(secret.Memory{"github-token/token": "s3cr3t"})}
	src := Source{Name: "github-issues", Type: "github", Connection: Connection{Repo: "ron96g/software-factory", Credential: credential.FromSecret(secret.Ref{Namespace: "default", Name: "github-token", Key: "token"})}}

	res, err := gh.PostComment(context.Background(), src, "42", "hello from the factory")
	if err != nil {
		t.Fatalf("post: %v", err)
	}
	if gotMethod != http.MethodPost || gotPath != "/repos/ron96g/software-factory/issues/42/comments" {
		t.Fatalf("request = %s %s", gotMethod, gotPath)
	}
	if gotBody != "hello from the factory" {
		t.Fatalf("body = %q", gotBody)
	}
	var out struct {
		ID int `json:"id"`
	}
	if err := json.Unmarshal(res, &out); err != nil || out.ID != 99 {
		t.Fatalf("result = %s (err %v)", res, err)
	}
}

func TestGitHubFetchErrorStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusBadGateway)
	}))
	defer srv.Close()
	gh := &GitHub{BaseURL: srv.URL}
	if _, err := gh.Fetch(context.Background(), Source{Name: "s", Connection: Connection{Repo: "o/r"}}); err == nil {
		t.Fatal("a non-2xx response must be an error")
	}
}
