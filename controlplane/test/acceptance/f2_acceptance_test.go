// Acceptance tests for F2 — GitLab support (ADR-0163, ADR-0172 §6): the `gitlab` and `gitlab-mr` connectors, the
// `gitlab-mr` repository host and the P2 follow-up capabilities, proven against a fake GitLab REST server.
// Registry: acceptance/criteria.yaml (ADR-0100).
package acceptance

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/credential"
	"github.com/ron96g/beltwise/controlplane/internal/forge"
	"github.com/ron96g/beltwise/controlplane/internal/outbox"
	"github.com/ron96g/beltwise/controlplane/internal/repository"
	"github.com/ron96g/beltwise/controlplane/internal/reviewmarker"
	"github.com/ron96g/beltwise/controlplane/internal/secret"
	"github.com/ron96g/beltwise/controlplane/internal/source"
	"github.com/ron96g/beltwise/controlplane/internal/workspace"
)

const (
	glProject = "grp/sub/app"
	glEncoded = "grp%2Fsub%2Fapp"
	glToken   = "glpat-secret-token-value"
	glMe      = "factory-bot"
)

type glNote struct {
	ID         int64             `json:"id"`
	Body       string            `json:"body"`
	Author     map[string]any    `json:"author"`
	CreatedAt  time.Time         `json:"created_at"`
	System     bool              `json:"system"`
	Resolvable bool              `json:"resolvable"`
	Resolved   bool              `json:"resolved"`
	Internal   bool              `json:"internal,omitempty"`
	Position   map[string]any    `json:"position,omitempty"`
	Awards     map[string]string `json:"-"`
}

type glDiscussion struct {
	ID             string    `json:"id"`
	IndividualNote bool      `json:"individual_note"`
	Notes          []*glNote `json:"notes"`
}

type glMR struct {
	IID          int64          `json:"iid"`
	Title        string         `json:"title"`
	Description  string         `json:"description"`
	WebURL       string         `json:"web_url"`
	Labels       []string       `json:"labels"`
	State        string         `json:"state"`
	SHA          string         `json:"sha"`
	SourceBranch string         `json:"source_branch"`
	TargetBranch string         `json:"target_branch"`
	DiffRefs     map[string]any `json:"diff_refs,omitempty"`
	Author       map[string]any `json:"author"`
	UpdatedAt    time.Time      `json:"updated_at"`
}

// fakeGitLab is a small in-memory GitLab REST API (/api/v4) for one project.
type fakeGitLab struct {
	mu          sync.Mutex
	issues      []map[string]any
	mrs         map[int64]*glMR
	discussions map[int64][]*glDiscussion
	approvedBy  map[int64][]string
	diffs       map[int64][]map[string]any
	notes       map[int64][]map[string]any // issue notes
	created     []map[string]any           // created issues
	pipelines   []map[string]any
	jobs        []map[string]any
	compare     map[string]any
	seq         int64
	calls       []string
	auth        []string
	// approveStatus, unapproveStatus and diffStatus answer those calls when non-zero.
	approveStatus, unapproveStatus, diffStatus int
	approveMessage                             string
	// failNext answers the next write with this status (once).
	failNext int
}

func newFakeGitLab() *fakeGitLab {
	return &fakeGitLab{mrs: map[int64]*glMR{}, discussions: map[int64][]*glDiscussion{}, approvedBy: map[int64][]string{},
		diffs: map[int64][]map[string]any{}, notes: map[int64][]map[string]any{}, seq: 1000}
}

func user(name string) map[string]any { return map[string]any{"username": name} }

func (f *fakeGitLab) note(author, body string) *glNote {
	f.seq++
	return &glNote{ID: f.seq, Body: body, Author: user(author), CreatedAt: time.Unix(1_700_000_000+f.seq, 0).UTC()}
}

var (
	glMRPath = regexp.MustCompile(`^merge_requests/(\d+)(/.*)?$`)
	glIsPath = regexp.MustCompile(`^issues/(\d+)(/notes)?$`)
)

func (f *fakeGitLab) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	path := strings.TrimPrefix(r.URL.EscapedPath(), "/api/v4/")
	f.calls = append(f.calls, r.Method+" "+path+"?"+r.URL.RawQuery)
	f.auth = append(f.auth, r.Header.Get("Authorization"))
	var in map[string]any
	if r.Body != nil {
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &in)
	}
	reply := func(status int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(v)
	}
	if r.Method != http.MethodGet && f.failNext != 0 {
		status := f.failNext
		f.failNext = 0
		reply(status, map[string]any{"message": map[string][]string{"title": {"is too long"}}})
		return
	}
	if path == "user" {
		reply(200, user(glMe))
		return
	}
	rest, ok := strings.CutPrefix(path, "projects/"+glEncoded)
	if !ok {
		reply(404, map[string]string{"message": "404 Project Not Found"})
		return
	}
	rest = strings.TrimPrefix(rest, "/")
	q := r.URL.Query()
	switch {
	case rest == "" && r.Method == http.MethodGet:
		reply(200, map[string]any{"default_branch": "trunk", "path_with_namespace": glProject})
	case rest == "issues" && r.Method == http.MethodGet:
		var out []map[string]any
		for _, i := range f.issues {
			if hasLabels(i["labels"].([]string), q.Get("labels")) {
				out = append(out, i)
			}
		}
		reply(200, out)
	case rest == "issues" && r.Method == http.MethodPost:
		f.created = append(f.created, in)
		reply(201, map[string]any{"iid": 99, "title": in["title"]})
	case glIsPath.MatchString(rest):
		m := glIsPath.FindStringSubmatch(rest)
		iid, _ := strconv.ParseInt(m[1], 10, 64)
		if m[2] != "" {
			in["id"] = len(f.notes[iid]) + 1
			f.notes[iid] = append(f.notes[iid], in)
			reply(201, in)
			return
		}
		for _, i := range f.issues {
			if i["iid"] == iid {
				reply(200, i)
				return
			}
		}
		reply(404, map[string]string{"message": "404 Not found"})
	case rest == "merge_requests" && r.Method == http.MethodGet:
		out := []*glMR{}
		for i := int64(1); i <= 100; i++ {
			mr, ok := f.mrs[i]
			if !ok || mr.State != "opened" || (q.Get("source_branch") != "" && mr.SourceBranch != q.Get("source_branch")) || !hasLabels(mr.Labels, q.Get("labels")) {
				continue
			}
			list := *mr
			list.DiffRefs = nil // the list has no diff_refs
			out = append(out, &list)
		}
		reply(200, out)
	case rest == "merge_requests" && r.Method == http.MethodPost:
		iid := int64(len(f.mrs) + 1)
		mr := &glMR{IID: iid, Title: in["title"].(string), Description: in["description"].(string), State: "opened",
			SourceBranch: in["source_branch"].(string), TargetBranch: in["target_branch"].(string), Author: user(glMe),
			WebURL: fmt.Sprintf("https://gitlab.example/%s/-/merge_requests/%d", glProject, iid)}
		f.mrs[iid] = mr
		reply(201, mr)
	case glMRPath.MatchString(rest):
		m := glMRPath.FindStringSubmatch(rest)
		iid, _ := strconv.ParseInt(m[1], 10, 64)
		mr, ok := f.mrs[iid]
		if !ok {
			reply(404, map[string]string{"message": "404 Not found"})
			return
		}
		f.serveMR(r, q, in, iid, mr, strings.TrimPrefix(m[2], "/"), reply)
	case rest == "pipelines":
		if q.Get("sha") == "" {
			reply(400, map[string]string{"error": "sha"})
			return
		}
		var out []map[string]any
		for _, p := range f.pipelines {
			if p["sha"] == q.Get("sha") {
				out = append(out, p)
			}
		}
		reply(200, out)
	case strings.HasPrefix(rest, "pipelines/") && strings.HasSuffix(rest, "/jobs"):
		reply(200, f.jobs)
	case rest == "repository/compare":
		reply(200, f.compare)
	default:
		reply(404, map[string]string{"message": "404 " + rest})
	}
}

func (f *fakeGitLab) serveMR(r *http.Request, q map[string][]string, in map[string]any, iid int64, mr *glMR, sub string, reply func(int, any)) {
	switch {
	case sub == "" && r.Method == http.MethodGet:
		reply(200, mr)
	case sub == "" && r.Method == http.MethodPut:
		if t, ok := in["title"].(string); ok {
			mr.Title = t
		}
		if d, ok := in["description"].(string); ok {
			mr.Description = d
		}
		reply(200, mr)
	case sub == "notes" && r.Method == http.MethodPost:
		n := f.note(glMe, in["body"].(string))
		f.discussions[iid] = append(f.discussions[iid], &glDiscussion{ID: fmt.Sprintf("%040x", n.ID), IndividualNote: true, Notes: []*glNote{n}})
		reply(201, n)
	case sub == "discussions" && r.Method == http.MethodGet:
		page, _ := strconv.Atoi(firstOf(q["page"]))
		per, _ := strconv.Atoi(firstOf(q["per_page"]))
		if page < 1 {
			page = 1
		}
		if per < 1 {
			per = 20
		}
		all := f.discussions[iid]
		lo, hi := min((page-1)*per, len(all)), min(page*per, len(all))
		reply(200, all[lo:hi])
	case sub == "discussions" && r.Method == http.MethodPost:
		pos, _ := in["position"].(map[string]any)
		if pos["new_path"] == "bad.go" {
			reply(400, map[string]any{"message": "400 Bad request - Note {:line_code=>[\"can't be blank\"]}"})
			return
		}
		n := f.note(glMe, in["body"].(string))
		n.Resolvable, n.Position = true, pos
		f.discussions[iid] = append(f.discussions[iid], &glDiscussion{ID: fmt.Sprintf("%040x", n.ID), Notes: []*glNote{n}})
		reply(201, map[string]any{"id": fmt.Sprintf("%040x", n.ID), "notes": []*glNote{n}})
	case strings.HasPrefix(sub, "discussions/") && strings.HasSuffix(sub, "/notes"):
		id := strings.TrimSuffix(strings.TrimPrefix(sub, "discussions/"), "/notes")
		for _, d := range f.discussions[iid] {
			if d.ID == id {
				n := f.note(glMe, in["body"].(string))
				n.Resolvable = true
				d.Notes = append(d.Notes, n)
				reply(201, n)
				return
			}
		}
		reply(404, map[string]string{"message": "404 Discussion Not Found"})
	case strings.HasPrefix(sub, "notes/") && strings.HasSuffix(sub, "/award_emoji"):
		id, _ := strconv.ParseInt(strings.TrimSuffix(strings.TrimPrefix(sub, "notes/"), "/award_emoji"), 10, 64)
		for _, d := range f.discussions[iid] {
			for _, n := range d.Notes {
				if n.ID != id {
					continue
				}
				if n.Awards == nil {
					n.Awards = map[string]string{}
				}
				name := in["name"].(string)
				if _, ok := n.Awards[name]; ok {
					reply(404, map[string]string{"message": "404 Award Emoji Name has already been taken"})
					return
				}
				n.Awards[name] = glMe
				reply(201, map[string]any{"name": name})
				return
			}
		}
		reply(404, map[string]string{"message": "404 Note Not Found"})
	case sub == "diffs" && f.diffStatus != 0:
		reply(f.diffStatus, map[string]string{"message": "boom"})
	case sub == "diffs":
		page, _ := strconv.Atoi(firstOf(q["page"]))
		if page > 1 {
			reply(200, []any{})
			return
		}
		reply(200, f.diffs[iid])
	case sub == "approvals":
		var by []map[string]any
		for _, u := range f.approvedBy[iid] {
			by = append(by, map[string]any{"user": user(u)})
		}
		reply(200, map[string]any{"approved_by": by})
	case sub == "approve":
		if f.approveStatus != 0 {
			msg := f.approveMessage
			if msg == "" {
				msg = "401 Unauthorized"
			}
			reply(f.approveStatus, map[string]string{"message": msg})
			return
		}
		f.approvedBy[iid] = append(f.approvedBy[iid], glMe)
		reply(201, map[string]any{"approved": true})
	case sub == "unapprove" && f.unapproveStatus != 0:
		reply(f.unapproveStatus, map[string]string{"message": "403 Forbidden"})
	case sub == "unapprove":
		var keep []string
		for _, u := range f.approvedBy[iid] {
			if u != glMe {
				keep = append(keep, u)
			}
		}
		f.approvedBy[iid] = keep
		reply(201, map[string]any{})
	default:
		reply(404, map[string]string{"message": "404 " + sub})
	}
}

func firstOf(v []string) string {
	if len(v) == 0 {
		return ""
	}
	return v[0]
}

func hasLabels(have []string, want string) bool {
	if want == "" {
		return true
	}
	for _, w := range strings.Split(want, ",") {
		found := false
		for _, h := range have {
			found = found || h == w
		}
		if !found {
			return false
		}
	}
	return true
}

func (f *fakeGitLab) callCount(prefix string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if strings.HasPrefix(c, prefix) {
			n++
		}
	}
	return n
}

var glSecret = secret.Ref{Namespace: "default", Name: "gitlab", Key: "token"}

// glSetup starts the fake on an `/api/v4` base and returns the client and a source of type typ addressing it through
// connection.url (a self-managed instance: the API suffix is appended by the connector).
func glSetup(t *testing.T, typ string) (*fakeGitLab, *source.GitLab, source.Source) {
	t.Helper()
	f := newFakeGitLab()
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	gl := &source.GitLab{BaseURL: "http://unused.invalid/api/v4", Tokens: credential.NewStatic(secret.Memory{"gitlab/token": glToken})}
	src := source.Source{Name: "gl", Type: typ, Connection: source.Connection{URL: srv.URL, Repo: glProject, Credential: credential.FromSecret(glSecret)}}
	return f, gl, src
}

// AC-F2-1: the `gitlab` source fetches open issues (labels, iid, fields), reads one issue, addresses a nested project
// path URL-encoded on a self-managed /api/v4 base, and authenticates with the Bearer token.
func TestAC_F2_1_GitLabIssuesAreFetched(t *testing.T) {
	f, gl, src := glSetup(t, "gitlab")
	src.Sync.Labels = []string{"factory"}
	f.issues = []map[string]any{
		{"iid": int64(3), "title": "Add x", "description": "please", "web_url": "https://gitlab.example/grp/sub/app/-/issues/3",
			"labels": []string{"factory", "x"}, "updated_at": "2026-12-01T10:00:00Z"},
		{"iid": int64(4), "title": "Other", "labels": []string{"x"}},
	}
	issues := source.GitLabIssues{GitLab: gl}
	items, err := issues.Fetch(context.Background(), src)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].ExternalID != "3" || items[0].Title != "Add x" || items[0].Description != "please" ||
		items[0].URL == "" || len(items[0].Labels) != 2 || items[0].UpdatedAt.IsZero() || items[0].Revision != "" {
		t.Fatalf("items = %+v", items)
	}
	it, err := issues.Get(context.Background(), src, "3")
	if err != nil || it.Title != "Add x" {
		t.Fatalf("get = %+v, %v", it, err)
	}
	if f.calls[0] != "GET projects/"+glEncoded+"/issues?state=opened&per_page=50&labels=factory" {
		t.Fatalf("call = %s", f.calls[0])
	}
	for _, a := range f.auth {
		if a != "Bearer "+glToken {
			t.Fatalf("auth header = %q", a)
		}
	}
	// No connection.url: the configured default base is used.
	def := &source.GitLab{BaseURL: strings.TrimSuffix(src.Connection.URL, "/") + "/api/v4/", Tokens: gl.Tokens}
	src.Connection.URL = ""
	if _, err := (source.GitLabIssues{GitLab: def}).Get(context.Background(), src, "3"); err != nil {
		t.Fatalf("default base: %v", err)
	}
}

func glMRFixture(f *fakeGitLab) {
	f.mrs[7] = &glMR{IID: 7, Title: "feat: a", Description: "adds a", WebURL: "https://gitlab.example/grp/sub/app/-/merge_requests/7",
		Labels: []string{"factory-review"}, State: "opened", SHA: "aaaa111", SourceBranch: "feat-a", Author: user("alice"),
		DiffRefs: map[string]any{"base_sha": "base000", "start_sha": "start000", "head_sha": "aaaa111"}}
	f.mrs[8] = &glMR{IID: 8, Title: "chore: b", Labels: []string{"x"}, State: "opened", SHA: "bbbb222", Author: user("bob")}
}

// AC-F2-2: `gitlab-mr` fetches labelled open merge requests pinned at their head, reads one with diff_refs.head_sha,
// and the Syncer creates WorkItems pinned at the head.
func TestAC_F2_2_GitLabMergeRequestsArePinnedAtTheirHead(t *testing.T) {
	f, gl, src := glSetup(t, "gitlab-mr")
	glMRFixture(f)
	src.Sync.Labels = []string{"factory-review"}
	src.Defaults = source.Defaults{WorkflowRef: "pr-review", RepositoryRefs: []string{"app"}}
	mrs := source.GitLabMergeRequests{GitLab: gl}
	it, err := mrs.Get(context.Background(), src, "7")
	if err != nil || it.Revision != "aaaa111" || it.ExternalID != "7" {
		t.Fatalf("get = %+v, %v", it, err)
	}
	reg := source.NewRegistry()
	reg.Register("gitlab-mr", mrs, mrs)
	c := testClient(t, testScheme(t))
	syncer := &source.Syncer{Client: c, Sources: &source.MemoryResolver{Sources: map[string]source.Source{"gl": src}}, Connectors: reg}
	created, _, err := syncer.Sync(context.Background(), "gl")
	if err != nil || created != 1 {
		t.Fatalf("sync: created=%d err=%v", created, err)
	}
	var list factoryv1.WorkItemList
	if err := c.List(context.Background(), &list); err != nil || len(list.Items) != 1 {
		t.Fatalf("items: %v %d", err, len(list.Items))
	}
	if list.Items[0].Spec.Revision != "aaaa111" || list.Items[0].Spec.Title != "feat: a" {
		t.Fatalf("item spec = %+v", list.Items[0].Spec)
	}
}

// AC-F2-3: comments on issues and merge requests, issue creation and an internal service-desk reply go through notes.
func TestAC_F2_3_GitLabWritesBackThroughNotes(t *testing.T) {
	f, gl, src := glSetup(t, "gitlab")
	glMRFixture(f)
	ctx := context.Background()
	issues := source.GitLabIssues{GitLab: gl}
	if _, err := issues.PostComment(ctx, src, "3", "hello"); err != nil {
		t.Fatal(err)
	}
	if _, err := issues.CreateIssue(ctx, src, source.IssueRequest{Title: "T", Body: "B"}); err != nil {
		t.Fatal(err)
	}
	if _, err := issues.PostReply(ctx, src, "3", source.ReplyRequest{Body: "secret note", Visibility: "internal"}); err != nil {
		t.Fatal(err)
	}
	if _, err := issues.PostReply(ctx, src, "3", source.ReplyRequest{Body: "x", Visibility: "shouty"}); !outbox.IsPermanent(err) {
		t.Fatalf("unknown visibility: %v", err)
	}
	if n := f.notes[3]; len(n) != 2 || n[0]["body"] != "hello" || n[1]["internal"] != true {
		t.Fatalf("issue notes = %v", n)
	}
	if len(f.created) != 1 || f.created[0]["description"] != "B" || f.created[0]["title"] != "T" {
		t.Fatalf("created = %v", f.created)
	}
	if _, err := (source.GitLabMergeRequests{GitLab: gl}).PostComment(ctx, src, "7", "on the MR"); err != nil {
		t.Fatal(err)
	}
	if d := f.discussions[7]; len(d) != 1 || d[0].Notes[0].Body != "on the MR" {
		t.Fatalf("mr notes = %+v", d)
	}
}

type glPusher struct{ pushed []string }

func (p *glPusher) PushBranch(_ context.Context, repo, commit, branch string) error {
	p.pushed = append(p.pushed, repo+"@"+commit+"→"+branch)
	return nil
}

// AC-F2-4: a GitLab remote is recognized by the `gitlab-mr` host, and a manual item's publish opens one merge request
// (default branch, Draft title, neutral number/url), finds it on redelivery, and a later publish rewrites it.
func TestAC_F2_4_ManualItemOpensOneMergeRequest(t *testing.T) {
	f, gl, _ := glSetup(t, "gitlab-mr")
	ctx := context.Background()
	// The host recognizes https, ssh and scp-like remotes with nested groups, on the API's hostname only.
	host := source.GitLabHost{APIBase: "https://gitlab.example:8443/api/v4"}
	for _, remote := range []string{"https://gitlab.example/grp/sub/app.git", "ssh://git@gitlab.example:2222/grp/sub/app.git", "git@gitlab.example:grp/sub/app.git"} {
		tgt, ok := host.Target(repository.Repository{Name: "app", GitURL: remote, GitCredential: credential.FromSecret(glSecret)})
		if !ok || tgt.Connection.Repo != glProject || tgt.Connection.Credential != credential.FromSecret(glSecret) || tgt.Connection.URL != "https://gitlab.example:8443/api/v4" {
			t.Fatalf("%s: target = %+v, %v", remote, tgt, ok)
		}
	}
	for _, remote := range []string{"https://github.com/grp/app.git", "https://gitlab.example/app.git", "https://gitlab.example/grp/-/app"} {
		if _, ok := host.Target(repository.Repository{Name: "app", GitURL: remote}); ok {
			t.Fatalf("%s was recognized", remote)
		}
	}

	// The fake server's own host serves as the GitLab instance.
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	apiBase := srv.URL + "/api/v4"
	reg := source.NewRegistry()
	mrs := source.GitLabMergeRequests{GitLab: &source.GitLab{BaseURL: apiBase, Tokens: gl.Tokens}}
	reg.Register("gitlab-mr", mrs, mrs)
	reg.RegisterPullRequests("gitlab-mr", mrs)
	reg.RegisterPullRequestUpdates("gitlab-mr", mrs)
	reg.Register("manual", nil, nil)
	hosts := source.NewRepositoryHosts(&repository.MemoryResolver{Repos: map[string]repository.Repository{
		"app": {Name: "app", GitURL: srv.URL + "/grp/sub/app.git", GitCredential: credential.FromSecret(glSecret)}}})
	hosts.Register("gitlab-mr", source.GitLabHost{APIBase: apiBase})
	pusher := &glPusher{}
	h := &source.PullRequestHandler{Sources: &source.MemoryResolver{Sources: map[string]source.Source{"manual": {Name: "manual", Type: "manual"}}},
		Connectors: reg, Branches: pusher, Hosts: hosts}
	payload, _ := json.Marshal(map[string]any{"head": "c0ffee", "branch": "factory/item-1", "repository": "app", "title": "Add x", "body": "why", "draft": true})
	d := outbox.Delivery{Namespace: "default", SourceRef: "manual", ExternalID: "item-1", Action: "publish-pr", Payload: payload, Owner: "item-1"}
	var res source.PullRequestResult
	for i := 0; i < 2; i++ {
		raw, err := h.Deliver(ctx, d)
		if err != nil {
			t.Fatalf("deliver %d: %v", i, err)
		}
		_ = json.Unmarshal(raw, &res)
		if res.Number != 1 || !strings.HasSuffix(res.URL, "/merge_requests/1") || res.Branch != "factory/item-1" {
			t.Fatalf("deliver %d: result = %+v", i, res)
		}
	}
	if len(f.mrs) != 1 || f.mrs[1].Title != "Draft: Add x" || f.mrs[1].TargetBranch != "trunk" || f.mrs[1].SourceBranch != "factory/item-1" || f.mrs[1].Description != "why" {
		t.Fatalf("mrs = %+v", f.mrs[1])
	}
	if f.callCount("POST projects/"+glEncoded+"/merge_requests?") != 1 {
		t.Fatalf("merge request opened %d times", f.callCount("POST projects/"+glEncoded+"/merge_requests?"))
	}
	// A later publish pushes and rewrites the title and description.
	payload, _ = json.Marshal(map[string]any{"head": "d00d", "branch": "factory/item-1", "repository": "app", "number": 1, "url": res.URL, "title": "Add x v2", "body": "why v2"})
	d.Payload = payload
	if _, err := h.Deliver(ctx, d); err != nil {
		t.Fatal(err)
	}
	if f.mrs[1].Title != "Add x v2" || f.mrs[1].Description != "why v2" || len(pusher.pushed) != 3 {
		t.Fatalf("after update: %+v, pushes %v", f.mrs[1], pusher.pushed)
	}
}

const glPatch = "@@ -1,3 +1,4 @@\n line1\n-old2\n+new2\n+new3\n line3"

// AC-F2-5: a review becomes positioned discussions + a summary note, with the verdict mapped to approve/unapprove,
// idempotent on redelivery; an unknown event posts nothing.
func TestAC_F2_5_ReviewIsPostedAsDiscussionsAndAVerdict(t *testing.T) {
	f, gl, src := glSetup(t, "gitlab-mr")
	glMRFixture(f)
	f.diffs[7] = []map[string]any{{"old_path": "a.go", "new_path": "a.go", "diff": glPatch}, {"old_path": "bad.go", "new_path": "bad.go", "diff": glPatch}}
	mrs := source.GitLabMergeRequests{GitLab: gl}
	ctx := context.Background()
	marker := reviewmarker.Format("item-1", "aaaa111")
	review := source.ReviewRequest{CommitID: "aaaa111", Event: forge.ReviewEventApprove, Body: "Looks good.\n\n" + marker, Findings: []source.ReviewFinding{
		{Path: "a.go", Line: 2, Message: "added line", Suggestion: "new2()"},
		{Path: "a.go", Line: 1, Message: "context line"},
		{Path: "a.go", Line: 2, Side: forge.SideOld, Message: "deleted line"},
		{Path: "a.go", Line: 40, Message: "outside"},
		{Path: "bad.go", Line: 2, Message: "position refused"},
		{Message: "general"},
	}}
	if _, err := mrs.PostReview(ctx, src, "7", source.ReviewRequest{Event: "maybe"}); !outbox.IsPermanent(err) {
		t.Fatalf("unknown event: %v", err)
	}
	if len(f.discussions[7]) != 0 {
		t.Fatal("an unknown event posted something")
	}
	for i := 0; i < 2; i++ {
		if _, err := mrs.PostReview(ctx, src, "7", review); err != nil {
			t.Fatalf("post %d: %v", i, err)
		}
	}
	ds := f.discussions[7]
	if len(ds) != 4 {
		t.Fatalf("discussions = %d, want 3 inline + 1 summary (no duplicate on redelivery)", len(ds))
	}
	pos := func(i int) map[string]any { return ds[i].Notes[0].Position }
	if p := pos(0); p["new_line"] != float64(2) || p["old_line"] != nil || p["head_sha"] != "aaaa111" || p["base_sha"] != "base000" || p["start_sha"] != "start000" ||
		!strings.Contains(ds[0].Notes[0].Body, "```suggestion:-0+0\nnew2()") || !strings.HasSuffix(ds[0].Notes[0].Body, marker) {
		t.Fatalf("added-line discussion = %+v %q", p, ds[0].Notes[0].Body)
	}
	if p := pos(1); p["new_line"] != float64(1) || p["old_line"] != float64(1) {
		t.Fatalf("context-line position = %+v", p)
	}
	if p := pos(2); p["old_line"] != float64(2) || p["new_line"] != nil {
		t.Fatalf("old-side position = %+v", p)
	}
	summary := ds[3].Notes[0].Body
	if !ds[3].IndividualNote || !strings.Contains(summary, "Findings outside the diff") || !strings.Contains(summary, "a.go:40") ||
		!strings.Contains(summary, "bad.go:2") || !strings.HasPrefix(summary, "Looks good.") || !strings.HasSuffix(summary, marker) {
		t.Fatalf("summary = %q", summary)
	}
	if got := f.approvedBy[7]; len(got) != 1 || got[0] != glMe {
		t.Fatalf("approved by %v, want once", got)
	}
	// request-changes revokes the approval and posts a note; comment posts only.
	review.Event, review.Findings, review.Body = forge.ReviewEventRequestChanges, nil, "Changes needed.\n\n"+marker
	if _, err := mrs.PostReview(ctx, src, "7", review); err != nil {
		t.Fatal(err)
	}
	if len(f.approvedBy[7]) != 0 || f.callCount("POST projects/"+glEncoded+"/merge_requests/7/unapprove") != 1 {
		t.Fatalf("approval not revoked: %v", f.approvedBy[7])
	}
	if rc := f.discussions[7][len(f.discussions[7])-1].Notes[0].Body; !strings.HasPrefix(rc, "> **Verdict: request changes.**") || !strings.Contains(rc, "Changes needed.") {
		t.Fatalf("request-changes note = %q", rc)
	}
	review.Event, review.Body = forge.ReviewEventComment, "Just a note.\n\n"+marker
	if _, err := mrs.PostReview(ctx, src, "7", review); err != nil {
		t.Fatal(err)
	}
	if f.callCount("POST projects/"+glEncoded+"/merge_requests/7/approve") != 1 || len(f.discussions[7]) != 6 {
		t.Fatalf("comment changed the verdict or posted wrongly: %d discussions", len(f.discussions[7]))
	}
	// A refused approval is posted as a comment stating the verdict, recorded neutrally.
	f.approveStatus = http.StatusUnauthorized
	review.Event, review.Body = forge.ReviewEventApprove, "Approve me.\n\n"+marker
	raw, err := mrs.PostReview(ctx, src, "7", review)
	if err != nil {
		t.Fatal(err)
	}
	var res struct {
		FactoryDowngrade map[string]string `json:"factoryDowngrade"`
	}
	_ = json.Unmarshal(raw, &res)
	last := f.discussions[7][len(f.discussions[7])-1].Notes[0].Body
	if res.FactoryDowngrade["requestedEvent"] != "approve" || res.FactoryDowngrade["postedEvent"] != "comment" || !strings.Contains(last, "Verdict: approve") {
		t.Fatalf("downgrade = %v, note %q", res.FactoryDowngrade, last)
	}
	// A redelivery after the approval became possible does not post the summary a second time (deduped on the marker).
	f.approveStatus = 0
	before := len(f.discussions[7])
	if _, err := mrs.PostReview(ctx, src, "7", review); err != nil || len(f.discussions[7]) != before {
		t.Fatalf("redelivery: %v, discussions %d → %d", err, before, len(f.discussions[7]))
	}
	// Self-approval refused with 405 (or a 422 saying so) is a downgrade too.
	for status, msg := range map[int]string{http.StatusMethodNotAllowed: "405 Method Not Allowed", http.StatusUnprocessableEntity: "Approval is not allowed for the author"} {
		f.approvedBy[7], f.approveStatus, f.approveMessage = nil, status, msg
		review.Body = fmt.Sprintf("Approve %d.\n\n%s", status, marker)
		raw, err := mrs.PostReview(ctx, src, "7", review)
		res.FactoryDowngrade = nil
		_ = json.Unmarshal(raw, &res)
		if err != nil || res.FactoryDowngrade["reason"] == "" {
			t.Fatalf("HTTP %d: %v, %s", status, err, raw)
		}
	}
	// A refused unapprove is recorded as a downgrade (approval-refused), never retried forever.
	f.approveStatus, f.approvedBy[7], f.unapproveStatus = 0, []string{glMe}, http.StatusForbidden
	review.Event, review.Body = forge.ReviewEventRequestChanges, "Still changes.\n\n"+marker
	raw, err = mrs.PostReview(ctx, src, "7", review)
	res.FactoryDowngrade = nil
	_ = json.Unmarshal(raw, &res)
	last = f.discussions[7][len(f.discussions[7])-1].Notes[0].Body
	if err != nil || res.FactoryDowngrade["reason"] != "approval-refused" || !strings.Contains(last, "Verdict: request changes") {
		t.Fatalf("unapprove refused: %v, %v, %q", err, res.FactoryDowngrade, last)
	}
	// A server error reading the diff is retried, not silently degraded; a 4xx degrades.
	f.diffStatus = http.StatusBadGateway
	review.Findings = []source.ReviewFinding{{Path: "a.go", Line: 3, Message: "x"}}
	if _, err := mrs.PostReview(ctx, src, "7", review); err == nil || outbox.IsPermanent(err) {
		t.Fatalf("5xx diff: %v", err)
	}
	f.diffStatus = http.StatusNotFound
	review.Body = "Degraded.\n\n" + marker
	if _, err := mrs.PostReview(ctx, src, "7", review); err != nil {
		t.Fatalf("4xx diff: %v", err)
	}
	if last := f.discussions[7][len(f.discussions[7])-1].Notes[0].Body; !strings.Contains(last, "a.go:3") {
		t.Fatalf("degraded note = %q", last)
	}
}

// AC-F2-5 (pagination): the idempotency lookup reads every page of discussions, so a summary on page 2 is not reposted.
func TestAC_F2_5_ReviewRedeliverySeesEveryDiscussionPage(t *testing.T) {
	f, gl, src := glSetup(t, "gitlab-mr")
	glMRFixture(f)
	for i := 0; i < 150; i++ {
		n := f.note("alice", fmt.Sprintf("chatter %d", i))
		f.discussions[7] = append(f.discussions[7], &glDiscussion{ID: fmt.Sprintf("c%d", i), IndividualNote: true, Notes: []*glNote{n}})
	}
	review := source.ReviewRequest{Event: forge.ReviewEventComment, Body: "Summary.\n\n" + reviewmarker.Format("item-1", "aaaa111")}
	mrs := source.GitLabMergeRequests{GitLab: gl}
	for i := 0; i < 2; i++ {
		if _, err := mrs.PostReview(context.Background(), src, "7", review); err != nil {
			t.Fatal(err)
		}
	}
	if len(f.discussions[7]) != 151 || f.callCount("GET projects/"+glEncoded+"/merge_requests/7/discussions?per_page=100&page=2") < 2 {
		t.Fatalf("discussions = %d", len(f.discussions[7]))
	}
}

// glThreadFixture: MR 7 with the factory's review (summary + one diff discussion), a human reply in it, a human thread,
// a human conversation note, a bot note, an approval and a pipeline.
func glThreadFixture(f *fakeGitLab) (factoryThread *glDiscussion, human *glDiscussion) {
	glMRFixture(f)
	marker := reviewmarker.Format("item-1", "aaaa111")
	summary := f.note(glMe, "Review.\n\n"+marker)
	f.discussions[7] = append(f.discussions[7], &glDiscussion{ID: "d-summary", IndividualNote: true, Notes: []*glNote{summary}})
	root := f.note(glMe, "nit\n\n"+marker)
	root.Resolvable, root.Position = true, map[string]any{"new_path": "a.go", "old_path": "a.go", "new_line": 2}
	reply := f.note("alice", "fixed it")
	reply.Resolvable = true
	sys := f.note("alice", "changed this line")
	sys.System = true
	factoryThread = &glDiscussion{ID: "0123456789abcdef0123456789abcdef01234567", Notes: []*glNote{root, reply, sys}}
	hroot := f.note("alice", "why this?")
	hroot.Resolvable, hroot.Resolved = true, true
	hroot.Position = map[string]any{"new_path": "b.go", "old_path": "b.go", "old_line": 5}
	human = &glDiscussion{ID: "fedcba9876543210fedcba9876543210fedcba98", Notes: []*glNote{hroot}}
	conv := f.note("carol", "general remark")
	bot := f.note("project_42_bot_abc", "coverage 80%")
	f.discussions[7] = append(f.discussions[7], factoryThread, human,
		&glDiscussion{ID: "d-conv", IndividualNote: true, Notes: []*glNote{conv}},
		&glDiscussion{ID: "d-bot", IndividualNote: true, Notes: []*glNote{bot}})
	f.approvedBy[7] = []string{"dave"}
	f.pipelines = []map[string]any{{"id": 55, "sha": "aaaa111"}}
	f.jobs = []map[string]any{{"name": "test", "stage": "test", "status": "success"}, {"name": "lint", "stage": "test", "status": "running"}}
	return factoryThread, human
}

// AC-F2-6: the pr-context snapshot maps discussions, notes, approvals and the pipeline's jobs neutrally.
func TestAC_F2_6_PullRequestContextFromDiscussionsAndPipelines(t *testing.T) {
	f, gl, src := glSetup(t, "gitlab-mr")
	ft, ht := glThreadFixture(f)
	snap, err := (source.GitLabMergeRequests{GitLab: gl}).PullRequestContext(context.Background(), src, "7", "aaaa111")
	if err != nil {
		t.Fatal(err)
	}
	snap.Attribute("item-1")
	if !snap.ResolutionKnown || len(snap.ReviewThreads) != 2 {
		t.Fatalf("threads = %+v", snap.ReviewThreads)
	}
	t0, t1 := snap.ReviewThreads[0], snap.ReviewThreads[1]
	if t0.ThreadID != ft.ID || t0.ID != ft.Notes[0].ID || t0.Path != "a.go" || t0.Line != 2 || t0.Resolved || len(t0.Comments) != 2 ||
		!t0.FactoryThread() || t0.FactoryComments != 1 || t0.Comments[1].AuthorKind != source.AuthorHuman {
		t.Fatalf("factory thread = %+v", t0)
	}
	if t1.ThreadID != ht.ID || t1.Path != "b.go" || t1.Line != 5 || !t1.Resolved || t1.FactoryThread() {
		t.Fatalf("human thread = %+v", t1)
	}
	if len(snap.Conversation) != 3 || snap.Conversation[1].Author != "carol" || snap.Conversation[2].AuthorKind != source.AuthorBot {
		t.Fatalf("conversation = %+v", snap.Conversation)
	}
	approvals := 0
	for _, r := range snap.Reviews {
		if r.State == "APPROVED" && r.Author == "dave" && r.Verdict == forge.ReviewEventApprove {
			approvals++
		}
	}
	if approvals != 1 {
		t.Fatalf("reviews = %+v", snap.Reviews)
	}
	if snap.CI.State != "pending" || len(snap.CI.Checks) != 2 {
		t.Fatalf("ci = %+v", snap.CI)
	}
	f.jobs = []map[string]any{{"name": "test", "status": "failed"}}
	snap, _ = (source.GitLabMergeRequests{GitLab: gl}).PullRequestContext(context.Background(), src, "7", "aaaa111")
	if snap.CI.State != "failure" {
		t.Fatalf("ci = %+v", snap.CI)
	}
}

// AC-F2-7: merge request state and replies in a discussion (by discussion id or root note id).
func TestAC_F2_7_FactoryMergeRequestIsWatchedAndAnswered(t *testing.T) {
	f, gl, src := glSetup(t, "gitlab-mr")
	ft, ht := glThreadFixture(f)
	mrs := source.GitLabMergeRequests{GitLab: gl}
	ctx := context.Background()
	for state, want := range map[string]string{"opened": source.PRStateOpen, "merged": source.PRStateMerged, "closed": source.PRStateClosed, "locked": source.PRStateClosed} {
		f.mrs[7].State = state
		st, err := mrs.PullRequestStatus(ctx, src, "7")
		if err != nil || st.State != want || st.Head != "aaaa111" || st.Branch != "feat-a" || st.URL == "" {
			t.Fatalf("%s: status = %+v, %v", state, st, err)
		}
	}
	if _, err := mrs.ReplyToReviewThread(ctx, src, "7", ht.ID, "answer by discussion id"); err != nil {
		t.Fatal(err)
	}
	// The feedback plan names a thread by its root note id (PRReplyHandler).
	reg := source.NewRegistry()
	reg.Register("gitlab-mr", mrs, mrs)
	reg.RegisterPullRequests("gitlab-mr", mrs)
	reg.RegisterReviewReplies("gitlab-mr", mrs)
	h := &source.PRReplyHandler{Sources: &source.MemoryResolver{Sources: map[string]source.Source{"gl": src}}, Connectors: reg}
	payload, _ := json.Marshal(source.PRReplyPayload{PullRequest: 7, Kind: "thread", ID: ft.Notes[0].ID, Body: "answer by root note"})
	if _, err := h.Deliver(ctx, outbox.Delivery{SourceRef: "gl", ExternalID: "7", Action: "publish-pr-reply", Payload: payload}); err != nil {
		t.Fatal(err)
	}
	if last := ht.Notes[len(ht.Notes)-1]; last.Body != "answer by discussion id" {
		t.Fatalf("human thread last = %q", last.Body)
	}
	if last := ft.Notes[len(ft.Notes)-1]; last.Body != "answer by root note" {
		t.Fatalf("factory thread last = %q", last.Body)
	}
	if _, err := mrs.ReplyToReviewThread(ctx, src, "7", "999999", "x"); !outbox.IsPermanent(err) {
		t.Fatalf("unknown root note: %v", err)
	}
}

// AC-F2-8: a follow-up round's verdicts award thumbsup/eyes (idempotent), an addressed thread without a reply gets the
// one "Addressed in" note, and the compare API feeds the review delta.
func TestAC_F2_8_FollowUpRoundsWorkOnGitLab(t *testing.T) {
	f, gl, src := glSetup(t, "gitlab-mr")
	ft, _ := glThreadFixture(f)
	mrs := source.GitLabMergeRequests{GitLab: gl}
	reg := source.NewRegistry()
	reg.Register("gitlab-mr", mrs, mrs)
	reg.RegisterPullRequestContext("gitlab-mr", mrs)
	reg.RegisterReviewReplies("gitlab-mr", mrs)
	reg.RegisterThreadAcknowledger("gitlab-mr", mrs)
	reg.RegisterRevisionComparer("gitlab-mr", mrs)
	h := &source.ReviewThreadHandler{Sources: &source.MemoryResolver{Sources: map[string]source.Source{"gl": src}}, Connectors: reg}
	ctx := context.Background()
	deliver := func(verdict string) error {
		p, _ := json.Marshal(map[string]string{"item": "item-1", "revision": "bbbb", "threadId": ft.ID, "verdict": verdict})
		_, err := h.Deliver(ctx, outbox.Delivery{SourceRef: "gl", ExternalID: "7", Action: "publish-review-thread", Payload: p})
		return err
	}
	for i := 0; i < 2; i++ {
		if err := deliver(forge.ThreadAddressed); err != nil {
			t.Fatalf("addressed %d: %v", i, err)
		}
	}
	reply := ft.Notes[1]
	if reply.Awards["thumbsup"] != glMe || len(ft.Notes) != 3 {
		t.Fatalf("awards = %v, notes %d (the author replied: no factory note)", reply.Awards, len(ft.Notes))
	}
	if err := deliver(forge.ThreadHandOver); err != nil || reply.Awards["eyes"] != glMe {
		t.Fatalf("hand-over: %v, awards %v", err, reply.Awards)
	}
	// A thread addressed by commits alone: thumbsup on the factory's comment and one "Addressed in" note.
	ft.Notes = ft.Notes[:1]
	for i := 0; i < 2; i++ {
		if err := deliver(forge.ThreadAddressed); err != nil {
			t.Fatalf("addressed by commits %d: %v", i, err)
		}
	}
	if ft.Notes[0].Awards["thumbsup"] != glMe || len(ft.Notes) != 2 || !strings.HasPrefix(ft.Notes[1].Body, "Addressed in bbbb.") {
		t.Fatalf("notes = %d, last %q", len(ft.Notes), ft.Notes[len(ft.Notes)-1].Body)
	}
	f.compare = map[string]any{"diffs": []map[string]any{{"old_path": "a.go", "new_path": "a.go", "diff": glPatch}}, "compare_timeout": false}
	files, truncated, err := mrs.CompareRevisions(ctx, src, "aaaa111", "bbbb")
	if err != nil || truncated || len(files) != 1 || files[0].Path != "a.go" || !source.ParsePatch(files[0].Patch).Added[2] {
		t.Fatalf("compare = %+v %v %v", files, truncated, err)
	}
	if f.callCount("GET projects/"+glEncoded+"/repository/compare?from=aaaa111&to=bbbb") != 1 {
		t.Fatalf("compare not called: %v", f.calls)
	}
}

// AC-F2-9: the composition root's registry and host are exercised through newConnectorRegistry's public contract —
// asserted in controlplane/cmd (TestAC_F2_9_*); here the issue type's merge request goes through the repository host.
func TestAC_F2_9_IssueItemMergeRequestOpensThroughTheRepositoryHost(t *testing.T) {
	f, gl, src := glSetup(t, "gitlab")
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	apiBase := srv.URL + "/api/v4"
	reg := source.NewRegistry()
	issues := source.GitLabIssues{GitLab: gl}
	mrs := source.GitLabMergeRequests{GitLab: &source.GitLab{BaseURL: apiBase, Tokens: gl.Tokens}}
	reg.Register("gitlab", issues, issues)
	reg.Register("gitlab-mr", mrs, mrs)
	reg.RegisterPullRequests("gitlab-mr", mrs)
	hosts := source.NewRepositoryHosts(&repository.MemoryResolver{Repos: map[string]repository.Repository{
		"app": {Name: "app", GitURL: srv.URL + "/grp/sub/app.git"}}})
	hosts.Register("gitlab-mr", source.GitLabHost{APIBase: apiBase})
	target, err := source.PullRequestTarget(context.Background(), &source.MemoryResolver{Sources: map[string]source.Source{"issues": src}}, reg, hosts, "issues", "app")
	if err != nil || target.Type != "gitlab-mr" || target.Connection.Repo != glProject {
		t.Fatalf("target = %+v, %v", target, err)
	}
}

// AC-F2-10: a refused GitLab write is readable, redacted and classified; a GitLab remote's git credential is the
// secretRef token, delivered through the credential helper.
func TestAC_F2_10_RefusalsAreClassifiedAndPushAuthenticates(t *testing.T) {
	f, gl, src := glSetup(t, "gitlab-mr")
	glMRFixture(f)
	mrs := source.GitLabMergeRequests{GitLab: gl}
	ctx := context.Background()
	for status, permanent := range map[int]bool{400: true, 403: true, 404: true, 422: true, 401: false, 429: false, 500: false, 503: false} {
		f.failNext = status
		err := mrs.UpdatePullRequest(ctx, src, 7, "t", "b")
		if err == nil || outbox.IsPermanent(err) != permanent {
			t.Fatalf("HTTP %d: err = %v, permanent = %v", status, err, outbox.IsPermanent(err))
		}
		first := strings.SplitN(err.Error(), "\n", 2)[0]
		if !strings.Contains(first, "GitLab refused") || !strings.Contains(first, "title is too long") || strings.Contains(err.Error(), glToken) {
			t.Fatalf("HTTP %d: error = %q", status, err)
		}
	}
	// The clone/push credential: git asks the helper for the remote and receives the token, never on a command line.
	env, err := workspace.CredentialEnv(ctx, credential.NewStatic(secret.Memory{"gitlab/token": glToken}), repository.Repository{Name: "app", GitURL: "https://gitlab.example/grp/sub/app.git", GitCredential: credential.FromSecret(glSecret)})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range env {
		if strings.Contains(e, glToken) && !strings.HasPrefix(e, "FACTORY_GIT_TOKEN=") {
			t.Fatalf("the token leaks into %q", e)
		}
	}
	cmd := exec.Command("git", "credential", "fill")
	cmd.Env = append([]string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir(), "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0"}, env...)
	cmd.Stdin = strings.NewReader("protocol=https\nhost=gitlab.example\npath=grp/sub/app.git\n\n")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git credential fill: %v", err)
	}
	if !strings.Contains(string(out), "password="+glToken) || !strings.Contains(string(out), "username=") {
		t.Fatalf("credential = %q", out)
	}
}
