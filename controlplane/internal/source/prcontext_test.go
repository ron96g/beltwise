package source

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestBoundCutsOnARuneBoundary(t *testing.T) {
	p := PRContext{Conversation: []PRComment{{Body: "a" + strings.Repeat("ä€😀", 2000)}}}
	p.Bound()
	body := p.Conversation[0].Body
	if !p.Truncated || !utf8.ValidString(body) || len(body) > maxPRBody+len("…") {
		t.Fatalf("truncated=%v valid=%v len=%d", p.Truncated, utf8.ValidString(body), len(body))
	}
}

func TestPullRequestContextDegradesWithoutGraphQL(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/graphql":
			http.Error(w, "nope", http.StatusBadGateway)
		case strings.HasSuffix(r.URL.Path, "/check-runs"):
			_, _ = w.Write([]byte(`{"total_count":0,"check_runs":[]}`))
		case strings.HasSuffix(r.URL.Path, "/status"):
			_, _ = w.Write([]byte(`{"statuses":[]}`))
		case strings.HasSuffix(r.URL.Path, "/pulls/7/comments"):
			_, _ = w.Write([]byte(`[{"id":1,"path":"a.go","line":2,"position":1,"user":{"login":"x","type":"User"},"body":"hm"}]`))
		default:
			_, _ = w.Write([]byte(`[]`))
		}
	}))
	defer srv.Close()
	g := GitHubPullRequests{GitHub: &GitHub{BaseURL: srv.URL}}
	ctx, err := g.PullRequestContext(context.Background(), Source{Connection: Connection{Repo: "o/r"}}, "7", "abc")
	if err != nil {
		t.Fatal(err)
	}
	if ctx.ResolutionKnown || len(ctx.ReviewThreads) != 1 || ctx.ReviewThreads[0].Resolved || ctx.CI.State != "none" {
		t.Fatalf("snapshot = %+v", ctx)
	}
}

func TestCheckRunsArePaginatedAndCapped(t *testing.T) {
	pages := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/check-runs"):
			pages++
			_, _ = w.Write([]byte(`{"total_count":1000,"check_runs":[` + strings.TrimSuffix(strings.Repeat(`{"name":"c","status":"completed","conclusion":"success"},`, 100), ",") + `]}`))
		case strings.HasSuffix(r.URL.Path, "/status"):
			_, _ = w.Write([]byte(`{"statuses":[]}`))
		case r.URL.Path == "/graphql":
			_, _ = w.Write([]byte(`{"data":{"repository":{"pullRequest":{"reviewThreads":{"pageInfo":{"hasNextPage":true},"nodes":[]}}}}}`))
		default:
			_, _ = w.Write([]byte(`[]`))
		}
	}))
	defer srv.Close()
	g := GitHubPullRequests{GitHub: &GitHub{BaseURL: srv.URL}}
	ctx, err := g.PullRequestContext(context.Background(), Source{Connection: Connection{Repo: "o/r"}}, "7", "abc")
	if err != nil {
		t.Fatal(err)
	}
	if pages != prContextPages || !ctx.Truncated || !ctx.ResolutionKnown || len(ctx.CI.Checks) != maxPRChecks {
		t.Fatalf("pages=%d truncated=%v checks=%d", pages, ctx.Truncated, len(ctx.CI.Checks))
	}
}
