// Acceptance tests for F1 — neutral forge seams (ADR-0163, rule 24): the factory's review vocabulary is forge-neutral
// and each connector translates it; forge-facing registries are keyed by host type; every GitHub write goes through one
// method-aware JSON helper; pr-context threads carry a stable neutral id.
// Registry: acceptance/criteria.yaml (ADR-0100).
package acceptance

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/outbox"
	"github.com/ron96g/beltwise/controlplane/internal/publish"
	"github.com/ron96g/beltwise/controlplane/internal/repository"
	"github.com/ron96g/beltwise/controlplane/internal/source"
)

func f1Build(t *testing.T, report string) (publish.Message, error) {
	t.Helper()
	item := &factoryv1.WorkItem{ObjectMeta: metav1.ObjectMeta{Name: "item-1", Namespace: "default"}}
	item.Spec.Revision = "abc"
	art := &factoryv1.Artifact{ObjectMeta: metav1.ObjectMeta{Name: "item-1-report"}}
	art.Spec.Content = report
	msgs, err := publish.Review{}.BuildAll(context.Background(), publish.Request{Item: item, Stage: "review",
		Effect: factoryv1.PublishEffectSpec{ArtifactRef: "pr-review-report"}, Artifact: art})
	if err != nil || len(msgs) == 0 {
		return publish.Message{}, err
	}
	return msgs[0], nil
}

// AC-F1-1: the prReview effect enqueues the neutral vocabulary: approve for an accepted verdict, request-changes
// otherwise, and finding sides new/old (a report's legacy RIGHT/LEFT normalized); an unknown side is refused.
func TestAC_F1_1_PrReviewEffectSpeaksTheNeutralVocabulary(t *testing.T) {
	for verdict, want := range map[string]string{"accepted": "approve", "partially-accepted": "request-changes", "rejected": "request-changes"} {
		msg, err := f1Build(t, `{"verdict":"`+verdict+`","findings":[{"path":"a.go","line":3,"side":"LEFT","message":"gone"},{"path":"a.go","line":4,"side":"new","message":"here"}]}`)
		if err != nil {
			t.Fatalf("%s: %v", verdict, err)
		}
		var p struct {
			Event    string `json:"event"`
			Findings []struct {
				Side string `json:"side"`
			} `json:"findings"`
		}
		_ = json.Unmarshal(msg.Payload, &p)
		if p.Event != want || len(p.Findings) != 2 || p.Findings[0].Side != "old" || p.Findings[1].Side != "new" {
			t.Fatalf("%s: payload %s, want event %s and sides old/new", verdict, msg.Payload, want)
		}
	}
	if _, err := f1Build(t, `{"verdict":"accepted","findings":[{"path":"a.go","line":3,"side":"middle","message":"x"}]}`); err == nil {
		t.Fatal("an unknown side was accepted")
	}
}

// f1GitHub records the GitHub review posts and answers PATCH /pulls/{n} with patchStatus.
type f1GitHub struct {
	mu          sync.Mutex
	reviews     []map[string]any
	patches     []string
	patchStatus int
}

func (f *f1GitHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/pulls/7/files"):
		if r.URL.Query().Get("page") != "1" {
			_, _ = io.WriteString(w, `[]`)
			return
		}
		_, _ = io.WriteString(w, `[{"filename":"a.go","patch":"@@ -1,3 +1,3 @@\n ctx\n-old\n+new\n tail"}]`)
	case r.Method == http.MethodGet && r.URL.Path == "/user":
		_, _ = io.WriteString(w, `{"login":"factory-bot"}`)
	case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/pulls/7"):
		_, _ = io.WriteString(w, `{"user":{"login":"alice"}}`)
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/pulls/7/reviews"):
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.reviews = append(f.reviews, body)
		_, _ = io.WriteString(w, `{"id":1}`)
	case r.Method == http.MethodPatch && strings.HasSuffix(r.URL.Path, "/pulls/7"):
		raw, _ := io.ReadAll(r.Body)
		f.patches = append(f.patches, string(raw))
		if f.patchStatus != 0 {
			w.WriteHeader(f.patchStatus)
			_, _ = io.WriteString(w, `{"message":"Validation Failed","errors":[{"message":"title is too long"}]}`)
			return
		}
		_, _ = io.WriteString(w, `{"number":7}`)
	default:
		http.NotFound(w, r)
	}
}

func f1Deliver(t *testing.T, gh *f1GitHub, payload string) (json.RawMessage, error) {
	t.Helper()
	srv := httptest.NewServer(gh)
	t.Cleanup(srv.Close)
	reg := source.NewRegistry()
	prs := source.GitHubPullRequests{GitHub: &source.GitHub{BaseURL: srv.URL}}
	reg.Register("github-pr", prs, prs)
	reg.RegisterReviews("github-pr", prs)
	h := &source.ReviewHandler{Connectors: reg, Sources: &source.MemoryResolver{Sources: map[string]source.Source{
		"prs": {Name: "prs", Type: "github-pr", Connection: source.Connection{Repo: "o/r"}},
	}}}
	return h.Deliver(context.Background(), outbox.Delivery{SourceRef: "prs", ExternalID: "7", Payload: json.RawMessage(payload)})
}

// AC-F1-2: the GitHub connector translates the neutral review event and finding side to GitHub's terms (approve →
// APPROVE, request-changes → REQUEST_CHANGES, comment → COMMENT; new → RIGHT, old → LEFT incl. start_side); a message
// queued before F1 with GitHub's spelling still delivers; an unknown event is a permanent error and nothing is posted.
func TestAC_F1_2_GitHubConnectorTranslatesTheVocabulary(t *testing.T) {
	for neutral, want := range map[string]string{"approve": "APPROVE", "request-changes": "REQUEST_CHANGES", "comment": "COMMENT", "REQUEST_CHANGES": "REQUEST_CHANGES"} {
		gh := &f1GitHub{}
		_, err := f1Deliver(t, gh, `{"event":"`+neutral+`","commitId":"abc","body":"b","findings":[`+
			`{"path":"a.go","line":2,"side":"old","message":"deleted line"},{"path":"a.go","startLine":1,"line":2,"message":"range on new"}]}`)
		if err != nil || len(gh.reviews) != 1 {
			t.Fatalf("%s: err %v, reviews %d", neutral, err, len(gh.reviews))
		}
		r := gh.reviews[0]
		comments, _ := r["comments"].([]any)
		if r["event"] != want || len(comments) != 2 {
			t.Fatalf("%s: posted %v, want event %s with 2 inline comments", neutral, r, want)
		}
		old, rng := comments[0].(map[string]any), comments[1].(map[string]any)
		if old["side"] != "LEFT" || rng["side"] != "RIGHT" || rng["start_side"] != "RIGHT" {
			t.Fatalf("%s: comment sides %v / %v, want LEFT and RIGHT (start_side RIGHT)", neutral, old, rng)
		}
	}
	gh := &f1GitHub{}
	_, err := f1Deliver(t, gh, `{"event":"merge-it","body":"b"}`)
	if err == nil || !outbox.IsPermanent(err) || len(gh.reviews) != 0 {
		t.Fatalf("unknown event: err %v (permanent %v), reviews %d", err, err != nil && outbox.IsPermanent(err), len(gh.reviews))
	}
}

// AC-F1-3: a review downgraded on the factory's own pull request records the downgrade in the neutral vocabulary
// (requestedEvent request-changes, postedEvent comment), while GitHub receives COMMENT.
func TestAC_F1_3_DowngradeIsRecordedInTheNeutralVocabulary(t *testing.T) {
	gh := &ownerGitHub{me: "factory-bot", author: "factory-bot"}
	review := c23Review
	review.Event = "request-changes"
	result, err := postC23Review(t, gh, review)
	if err != nil {
		t.Fatal(err)
	}
	d, _ := result["factoryDowngrade"].(map[string]any)
	if d["requestedEvent"] != "request-changes" || d["postedEvent"] != "comment" {
		t.Fatalf("downgrade = %v, want request-changes → comment", d)
	}
	posted := gh.posted()
	if len(posted) == 0 || posted[len(posted)-1]["event"] != "COMMENT" {
		t.Fatalf("GitHub received %v, want a COMMENT review", posted)
	}
}

type f1Host struct{ prefix string }

func (h f1Host) Target(repo repository.Repository) (source.Source, bool) {
	if !strings.HasPrefix(repo.GitURL, h.prefix) {
		return source.Source{}, false
	}
	return source.Source{Name: "repository/" + repo.Name, Connection: source.Connection{Repo: "o/" + repo.Name}}, true
}

// AC-F1-4: the repository-host registry is keyed by host type: a remote resolves to the one host that recognizes it and
// the target's type is that host type; a remote no host recognizes has no target; a remote two host types claim is a
// permanent error (never resolved by registration order); an empty or duplicate host type is refused at registration.
func TestAC_F1_4_RepositoryHostRegistryIsKeyedByHostType(t *testing.T) {
	repos := &repository.MemoryResolver{Repos: map[string]repository.Repository{
		"gh":    {Name: "gh", GitURL: "https://github.com/o/gh.git"},
		"lab":   {Name: "lab", GitURL: "https://gitlab.example/o/lab.git"},
		"other": {Name: "other", GitURL: "https://elsewhere/o/other.git"},
	}}
	hosts := source.NewRepositoryHosts(repos)
	hosts.Register("github", source.GitHubHost{})
	hosts.Register("gitlab", f1Host{prefix: "https://gitlab.example/"})
	ctx := context.Background()
	for name, want := range map[string]string{"gh": "github", "lab": "gitlab"} {
		got, ok, err := hosts.Target(ctx, name)
		if err != nil || !ok || got.Type != want {
			t.Fatalf("%s: target %+v ok %v err %v, want type %s", name, got, ok, err, want)
		}
	}
	if _, ok, err := hosts.Target(ctx, "other"); ok || err != nil {
		t.Fatalf("unrecognized remote: ok %v err %v", ok, err)
	}
	hosts.Register("github-mirror", f1Host{prefix: "https://github.com/"})
	if _, _, err := hosts.Target(ctx, "gh"); err == nil || !outbox.IsPermanent(err) {
		t.Fatalf("a remote two host types claim: err %v, want a permanent error", err)
	}
	for _, typ := range []string{"", "github"} {
		func() {
			defer func() {
				if recover() == nil {
					t.Fatalf("Register(%q) did not panic", typ)
				}
			}()
			hosts.Register(typ, source.GitHubHost{})
		}()
	}
	if got := strings.Join(hosts.Types(), ","); got != "github,github-mirror,gitlab" {
		t.Fatalf("types = %s", got)
	}
}

// AC-F1-5: a pull request update (PATCH) goes through the same write path as every POST: the forge's refusal is a
// readable first line, a 422 is a permanent error, and a rate limit (429) stays retryable.
func TestAC_F1_5_PatchSharesTheWritePath(t *testing.T) {
	src := func(url string) source.Source {
		return source.Source{Name: "prs", Type: "github-pr", Connection: source.Connection{Repo: "o/r"}}
	}
	gh := &f1GitHub{}
	srv := httptest.NewServer(gh)
	t.Cleanup(srv.Close)
	conn := &source.GitHub{BaseURL: srv.URL}
	if err := conn.UpdatePullRequest(context.Background(), src(srv.URL), 7, "T", "B"); err != nil || len(gh.patches) != 1 || !strings.Contains(gh.patches[0], `"title":"T"`) {
		t.Fatalf("update: err %v, patches %v", err, gh.patches)
	}
	gh.patchStatus = http.StatusUnprocessableEntity
	err := conn.UpdatePullRequest(context.Background(), src(srv.URL), 7, "T", "B")
	var se *source.StatusError
	if err == nil || !outbox.IsPermanent(err) || !errors.As(err, &se) || !strings.Contains(strings.SplitN(err.Error(), "\n", 2)[0], "title is too long") {
		t.Fatalf("422: err %v, want a permanent StatusError whose first line names the forge's error", err)
	}
	gh.patchStatus = http.StatusTooManyRequests
	if err := conn.UpdatePullRequest(context.Background(), src(srv.URL), 7, "T", "B"); err == nil || outbox.IsPermanent(err) {
		t.Fatalf("429: err %v, want a retryable error", err)
	}
}

// AC-F1-6: every pr-context review thread carries a stable, forge-neutral threadId (a string): the same thread has the
// same id in every snapshot, and the snapshot validates against the pr-context ArtifactType.
func TestAC_F1_6_PrContextThreadsHaveAStableNeutralID(t *testing.T) {
	gh := &fakePRGitHub{}
	srv := httptest.NewServer(gh.handler(t))
	t.Cleanup(srv.Close)
	prs := source.GitHubPullRequests{GitHub: &source.GitHub{BaseURL: srv.URL}}
	src := source.Source{Name: "app-prs", Type: "github-pr", Connection: source.Connection{Repo: "acme/app"}}
	ids := func() []string {
		ctx, err := prs.PullRequestContext(context.Background(), src, "7", c20Revision)
		if err != nil {
			t.Fatal(err)
		}
		out := make([]string, 0, len(ctx.ReviewThreads))
		for _, th := range ctx.ReviewThreads {
			out = append(out, th.ThreadID)
		}
		raw, _ := json.Marshal(ctx)
		if !strings.Contains(string(raw), `"threadId":"`) {
			t.Fatalf("snapshot has no threadId: %s", raw)
		}
		return out
	}
	first, second := ids(), ids()
	if strings.Join(first, ",") != "1,3" || strings.Join(first, ",") != strings.Join(second, ",") {
		t.Fatalf("thread ids %v then %v, want 1,3 both times", first, second)
	}
	// That the authored pr-context ArtifactType declares threadId is a definition test in the manifests repository
	// (ADR-0195).
}

// AC-F1-7: no core package (everything under controlplane/internal except the GitHub connector's own files) and no
// workflow, agent or skill spells GitHub's review events or comment sides; they use the neutral vocabulary. The
// definitions half runs in the manifests repository (ADR-0195).
func TestAC_F1_7_CoreHasNoGitHubReviewVocabulary(t *testing.T) {
	root := repoRoot(t)
	forbidden := regexp.MustCompile(`"(APPROVE|REQUEST_CHANGES|RIGHT|LEFT)"|side: (LEFT|RIGHT)\b|event: (APPROVE|REQUEST_CHANGES|COMMENT)\b`)
	var hits []string
	check := func(dir string, keep func(string) bool) {
		_ = filepath.WalkDir(filepath.Join(root, dir), func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !keep(p) {
				return nil
			}
			raw, _ := os.ReadFile(p)
			for i, line := range strings.Split(string(raw), "\n") {
				if forbidden.MatchString(line) {
					rel, _ := filepath.Rel(root, p)
					hits = append(hits, rel+":"+itoa(i+1)+": "+strings.TrimSpace(line))
				}
			}
			return nil
		})
	}
	check("controlplane/internal", func(p string) bool {
		base := filepath.Base(p)
		connector := strings.Contains(p, string(filepath.Separator)+"source"+string(filepath.Separator)) && strings.HasPrefix(base, "github")
		return strings.HasSuffix(p, ".go") && !strings.HasSuffix(p, "_test.go") && !connector
	})
	// The workflows, agents and skills are checked by the manifests repository's definition tests (ADR-0195).
	if len(hits) > 0 {
		t.Fatalf("GitHub review vocabulary outside the connector:\n%s", strings.Join(hits, "\n"))
	}
}

func repoRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func itoa(n int) string { return strconv.Itoa(n) }
