// Acceptance tests for C9 — review findings land inline (ADR-0094 §5): the pr-review-report's paths are file paths, and
// the github-pr connector inlines only findings on the pull request's diff.
// Registry: acceptance/criteria.yaml (ADR-0100).
package acceptance

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/ron96g/beltwise/controlplane/internal/source"
)

func reviewReport(findings string) string {
	return `{"verdict":"partially-accepted","summary":"Adds Spectre listeners to the control plane API.",` +
		`"rationale":"The model is sound but one edge is wrong.","accepted":["the schema"],` +
		`"requiredChanges":["fix the edge"],"findings":[` + findings + `]}`
}

// AC-C9-1: a finding whose path carries a location suffix or is not a file path is refused by publish_artifact with a
// structured repair error naming the finding; a file path with line/startLine, and a general finding with no path, are
// accepted.
func TestAC_C9_1_ReviewFindingPathsAreFilePaths(t *testing.T) {
	scheme := testScheme(t)
	run := planRun("run-1", "analyze")
	run.Spec.Outputs = []string{"pr-review-report"}
	c := testClient(t, scheme, artifactTypeResource(t, "pr-review-report"), planItem("item-1"), run)
	surface, issuer := toolSurface(c)

	bad := []string{
		`{"severity":"blocking","path":"controlplane-api/internal/files/controller.go:51-52","message":"The handler ignores the error."}`,
		`{"severity":"non-blocking","path":"verification: AC-10/AC-11/AC-12/AC-13","message":"The criteria are not covered."}`,
		`{"severity":"blocking","path":"/abs/file.go","message":"absolute path"}`,
		`{"severity":"blocking","path":"a/../b.go","message":"dot-dot segment"}`,
		`{"severity":"blocking","path":"a/b.go#L51","message":"anchor suffix"}`,
		`{"severity":"blocking","line":3,"message":"a line without a path"}`,
	}
	for _, f := range bad {
		got, code := callTool(t, surface, issuer, "run-1", "publish_artifact", publishPlan("pr-review-report", reviewReport(f)))
		if code != http.StatusOK || got["accepted"] != false {
			t.Fatalf("%s: publish_artifact (%d) = %+v, want a repair error", f, code, got)
		}
		violations, _ := got["violations"].([]any)
		raw, _ := json.Marshal(violations)
		if len(violations) == 0 || !strings.Contains(string(raw), "/findings/0") {
			t.Fatalf("%s: violations %s do not point at the finding", f, raw)
		}
	}
	if n := len(listArtifacts(t, c)); n != 0 {
		t.Fatalf("a refused report was recorded (%d artifacts)", n)
	}
	good := `{"severity":"blocking","path":"controlplane-api/internal/files/controller.go","startLine":51,"line":52,"message":"The handler ignores the error."},` +
		`{"severity":"non-blocking","message":"Verification: AC-10..AC-13 are not covered by a test."}`
	got, code := callTool(t, surface, issuer, "run-1", "publish_artifact", publishPlan("pr-review-report", reviewReport(good)))
	if code != http.StatusOK || got["accepted"] != true {
		t.Fatalf("a conforming report = (%d) %+v", code, got)
	}
}

// fakeGitHub serves a pull request's files and records the posted review; reject422 makes it refuse inline comments.
type fakeGitHub struct {
	mu        sync.Mutex
	reviews   []map[string]any
	reject422 bool
}

func (f *fakeGitHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/pulls/7/files"):
		page := r.URL.Query().Get("page")
		if page != "1" {
			_, _ = io.WriteString(w, `[]`)
			return
		}
		_, _ = io.WriteString(w, `[{"filename":"api/files/controller.go","patch":"@@ -48,4 +48,6 @@ func h() {\n ctx\n-old\n+new\n+added\n+more\n tail"},`+
			`{"filename":"logo.png"}]`)
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/pulls/7/reviews"):
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		f.reviews = append(f.reviews, body)
		reject := f.reject422 && body["comments"] != nil
		f.mu.Unlock()
		if reject {
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = io.WriteString(w, `{"message":"Unprocessable Entity","errors":["Line could not be resolved"]}`)
			return
		}
		_, _ = io.WriteString(w, `{"id":1}`)
	default:
		http.NotFound(w, r)
	}
}

func postTestReview(t *testing.T, gh *fakeGitHub) {
	t.Helper()
	srv := httptest.NewServer(gh)
	t.Cleanup(srv.Close)
	conn := &source.GitHub{BaseURL: srv.URL}
	src := source.Source{Name: "prs", Type: "github-pr", Connection: source.Connection{Repo: "o/r"}}
	_, err := conn.PostReview(context.Background(), src, "7", source.ReviewRequest{
		Event: "request-changes", CommitID: "abc", Body: "**Review verdict: partially-accepted**",
		Findings: []source.ReviewFinding{
			{Path: "api/files/controller.go", StartLine: 50, Line: 51, Message: "inline range"},
			{Path: "api/files/controller.go", Line: 49, Side: "old", Message: "deleted line"},
			{Path: "api/files/controller.go", Line: 90, Message: "outside the hunk"},
			{Path: "api/other.go", Line: 3, Message: "file not in the diff"},
			{Path: "logo.png", Line: 1, Message: "no patch"},
			{Message: "general note"},
		},
	})
	if err != nil {
		t.Fatalf("PostReview: %v", err)
	}
}

// AC-C9-2: the connector inlines only findings on commentable diff lines; the others are listed in the body under
// "Findings outside the diff" with their location, and the review is posted.
func TestAC_C9_2_ConnectorInlinesOnlyDiffFindings(t *testing.T) {
	gh := &fakeGitHub{}
	postTestReview(t, gh)
	if len(gh.reviews) != 1 {
		t.Fatalf("reviews posted = %d, want 1", len(gh.reviews))
	}
	review := gh.reviews[0]
	comments, _ := review["comments"].([]any)
	if len(comments) != 2 {
		t.Fatalf("inline comments = %v, want the range and the deleted line", comments)
	}
	first := comments[0].(map[string]any)
	if first["path"] != "api/files/controller.go" || first["line"] != float64(51) || first["start_line"] != float64(50) {
		t.Fatalf("first comment = %v", first)
	}
	body := review["body"].(string)
	for _, want := range []string{"**Findings outside the diff**", "`api/files/controller.go:90`", "`api/other.go:3`", "`logo.png:1`"} {
		if !strings.Contains(body, want) {
			t.Fatalf("body misses %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "inline range") {
		t.Fatalf("an inlined finding is duplicated in the body")
	}
}

// AC-C9-3: if GitHub still rejects the inline comments (422), the review is posted once more with every located finding
// in the body, so one bad finding never fails the whole review.
func TestAC_C9_3_RejectedCommentsFallBackToTheBody(t *testing.T) {
	gh := &fakeGitHub{reject422: true}
	postTestReview(t, gh)
	if len(gh.reviews) != 2 {
		t.Fatalf("attempts = %d, want 2 (inline, then body only)", len(gh.reviews))
	}
	final := gh.reviews[1]
	if final["comments"] != nil {
		t.Fatalf("the fallback still carries comments: %v", final["comments"])
	}
	if body := final["body"].(string); !strings.Contains(body, "`api/files/controller.go:50-51`") || !strings.Contains(body, "deleted line") {
		t.Fatalf("fallback body misses the findings:\n%s", body)
	}
}
