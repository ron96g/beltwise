// Acceptance tests for B1 — a work item's base (ADR-0168): the typed spec.base and its CEL rules, resolution at
// creation through the repository host registry (fake GitHub and GitLab servers), the base preview, and the
// base-context input. Registry: acceptance/criteria.yaml.
package acceptance

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/checks"
	"github.com/ron96g/beltwise/controlplane/internal/repository"
	runtimepkg "github.com/ron96g/beltwise/controlplane/internal/runtime"
	"github.com/ron96g/beltwise/controlplane/internal/source"
	"github.com/ron96g/beltwise/controlplane/internal/transcript"
	"github.com/ron96g/beltwise/controlplane/internal/ui"
)

const (
	b1PRHead     = "1111111111111111111111111111111111111111"
	b1BranchTip  = "2222222222222222222222222222222222222222"
	b1CommitFull = "3333333333333333333333333333333333333333"
)

// fakeBaseGitHub serves the reads a base resolution and a base log need. Every other path is a 404.
type fakeBaseGitHub struct{ calls atomic.Int32 }

func (f *fakeBaseGitHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.calls.Add(1)
	w.Header().Set("Content-Type", "application/json")
	write := func(v any) { _ = json.NewEncoder(w).Encode(v) }
	same := map[string]any{"full_name": "acme/app"}
	switch r.URL.EscapedPath() {
	case "/repos/acme/app/pulls/12":
		write(map[string]any{"number": 12, "title": "Add retries", "html_url": "https://github.com/acme/app/pull/12", "state": "open",
			"head": map[string]any{"sha": b1PRHead, "ref": "feat/retries", "repo": same}, "base": map[string]any{"repo": same}})
	case "/repos/acme/app/pulls/13":
		write(map[string]any{"number": 13, "state": "closed", "head": map[string]any{"sha": "x", "repo": same}, "base": map[string]any{"repo": same}})
	case "/repos/acme/app/pulls/14":
		write(map[string]any{"number": 14, "state": "open", "head": map[string]any{"sha": "x", "repo": map[string]any{"full_name": "fork/app"}}, "base": map[string]any{"repo": same}})
	case "/repos/acme/app/branches/feat%2Fx":
		write(map[string]any{"commit": map[string]any{"sha": b1BranchTip}})
	case "/repos/acme/app/commits/3333333":
		write(map[string]any{"sha": b1CommitFull})
	case "/repos/acme/app":
		write(map[string]any{"default_branch": "main"})
	case "/repos/acme/app/compare/main..." + b1BranchTip:
		var commits []map[string]any
		for i := 0; i < source.MaxBaseCommits+5; i++ {
			commits = append(commits, map[string]any{"sha": fmt.Sprintf("c%02d", i), "commit": map[string]any{"message": fmt.Sprintf("change %d\n\nbody", i), "author": map[string]any{"name": "ann"}}})
		}
		write(map[string]any{"commits": commits})
	default:
		w.WriteHeader(http.StatusNotFound)
		write(map[string]string{"message": "Not Found"})
	}
}

// fakeBaseGitLab serves a GitLab project's base reads.
type fakeBaseGitLab struct{}

func (fakeBaseGitLab) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	write := func(v any) { _ = json.NewEncoder(w).Encode(v) }
	p := strings.TrimPrefix(r.URL.EscapedPath(), "/api/v4/projects/grp%2Fapp")
	switch p {
	case "/merge_requests/5":
		write(map[string]any{"iid": 5, "title": "Tune cache", "web_url": "https://gl/grp/app/-/merge_requests/5", "state": "opened", "source_branch": "tune",
			"source_project_id": 1, "target_project_id": 1, "diff_refs": map[string]any{"head_sha": b1PRHead}})
	case "/merge_requests/6":
		write(map[string]any{"iid": 6, "state": "opened", "source_project_id": 2, "target_project_id": 1, "sha": "x"})
	case "/merge_requests/7":
		write(map[string]any{"iid": 7, "state": "merged", "source_project_id": 1, "target_project_id": 1, "sha": "x"})
	case "/repository/branches/feat%2Fx":
		write(map[string]any{"commit": map[string]any{"id": b1BranchTip}})
	case "/repository/commits/3333333":
		write(map[string]any{"id": b1CommitFull})
	case "":
		write(map[string]any{"default_branch": "trunk"})
	case "/repository/compare":
		if r.URL.Query().Get("from") != "trunk" || r.URL.Query().Get("to") != b1CommitFull {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		write(map[string]any{"commits": []map[string]any{{"id": "g1", "title": "first", "author_name": "bo"}}})
	default:
		w.WriteHeader(http.StatusNotFound)
		write(map[string]string{"message": "404 Not Found"})
	}
}

// b1Forges starts both fake forges and returns the base resolver the composition root would wire, with the hosts:
// repository `app` on GitHub, `glapp` on GitLab, `local` on no forge.
func b1Forges(t *testing.T) (source.Bases, *source.Registry, *source.RepositoryHosts, *fakeBaseGitHub) {
	t.Helper()
	gh := &fakeBaseGitHub{}
	ghSrv := httptest.NewServer(gh)
	t.Cleanup(ghSrv.Close)
	glSrv := httptest.NewServer(fakeBaseGitLab{})
	t.Cleanup(glSrv.Close)
	// A distinct host name, so exactly one host type claims each remote.
	glURL := strings.Replace(glSrv.URL, "127.0.0.1", "localhost", 1)
	reg := source.NewRegistry()
	prs := source.GitHubPullRequests{GitHub: &source.GitHub{BaseURL: ghSrv.URL}}
	reg.Register("github", prs, prs)
	reg.RegisterBaseResolver("github", prs)
	reg.RegisterBaseLog("github", prs)
	reg.RegisterPullRequestContext("github", prs)
	mrs := source.GitLabMergeRequests{GitLab: &source.GitLab{BaseURL: glURL + "/api/v4"}}
	reg.Register("gitlab-mr", mrs, mrs)
	reg.RegisterBaseResolver("gitlab-mr", mrs)
	reg.RegisterBaseLog("gitlab-mr", mrs)
	hosts := source.NewRepositoryHosts(&repository.MemoryResolver{Repos: map[string]repository.Repository{
		"app":   {Name: "app", GitURL: ghSrv.URL + "/acme/app.git"},
		"app2":  {Name: "app2", GitURL: ghSrv.URL + "/acme/app"},
		"glapp": {Name: "glapp", GitURL: glURL + "/grp/app.git"},
		"local": {Name: "local", GitURL: "/srv/git/local"},
	}})
	hosts.Register("github", source.GitHubHost{APIBase: ghSrv.URL})
	hosts.Register("gitlab-mr", source.GitLabHost{APIBase: glURL + "/api/v4"})
	return source.Bases{Hosts: hosts, Resolvers: reg}, reg, hosts, gh
}

func b1Repos() []client.Object {
	var out []client.Object
	for _, n := range []string{"app", "app2", "glapp", "local"} {
		out = append(out, &factoryv1.Repository{ObjectMeta: metav1.ObjectMeta{Name: n, Namespace: "default"}})
	}
	return out
}

func b1Handler(t *testing.T, objs ...client.Object) (string, client.Client) {
	t.Helper()
	bases, _, _, _ := b1Forges(t)
	c := testClient(t, testScheme(t), append(b1Repos(), objs...)...)
	return uiServer(t, &ui.Handler{Client: c, Recorder: transcript.NewMemory(), Namespace: "default", Bases: bases}), c
}

func workItems(t *testing.T, c client.Client) []factoryv1.WorkItem {
	t.Helper()
	var list factoryv1.WorkItemList
	if err := c.List(context.Background(), &list); err != nil {
		t.Fatal(err)
	}
	return list.Items
}

// AC-B1-1: spec.base is typed and validated by the API server: the field matching kind is required, the repository is
// one of repositoryRefs, the resolved revision is present, and base is immutable once the item exists.
func TestAC_B1_1_BaseIsValidatedAndImmutable(t *testing.T) {
	c := definitionClient(t)
	ctx := context.Background()
	mk := func(name string, base *factoryv1.WorkItemBase, revision string) *factoryv1.WorkItem {
		return &factoryv1.WorkItem{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"}, Spec: factoryv1.WorkItemSpec{
			Title: name, SourceRef: factoryv1.LocalRef{Name: "manual"}, RepositoryRefs: []factoryv1.LocalRef{{Name: "app"}}, Revision: revision, Base: base}}
	}
	refused := map[string]*factoryv1.WorkItem{
		"base.pullRequest is required":       mk("b1-no-number", &factoryv1.WorkItemBase{Repository: "app", Kind: "pullRequest"}, b1PRHead),
		"base.branch is required":            mk("b1-no-branch", &factoryv1.WorkItemBase{Repository: "app", Kind: "branch"}, b1PRHead),
		"base.commit is required":            mk("b1-no-commit", &factoryv1.WorkItemBase{Repository: "app", Kind: "commit"}, b1PRHead),
		"must be one of spec.repositoryRefs": mk("b1-other-repo", &factoryv1.WorkItemBase{Repository: "other", Kind: "branch", Branch: "x"}, b1PRHead),
		"spec.base requires spec.revision":   mk("b1-no-revision", &factoryv1.WorkItemBase{Repository: "app", Kind: "branch", Branch: "x"}, ""),
	}
	for want, item := range refused {
		err := c.Create(ctx, item)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%s: err = %v, want %q", item.Name, err, want)
		}
	}
	item := mk("b1-ok", &factoryv1.WorkItemBase{Repository: "app", Kind: "pullRequest", PullRequest: 12}, b1PRHead)
	if err := c.Create(ctx, item); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Delete(ctx, item) })
	item.Spec.Base.PullRequest = 13
	if err := c.Update(ctx, item); err == nil || !strings.Contains(err.Error(), "spec.base is immutable") {
		t.Fatalf("changing the base: %v", err)
	}
	var fresh factoryv1.WorkItem
	_ = c.Get(ctx, client.ObjectKeyFromObject(item), &fresh)
	fresh.Spec.Base = nil
	if err := c.Update(ctx, &fresh); err == nil || !strings.Contains(err.Error(), "spec.base is immutable") {
		t.Fatalf("removing the base: %v", err)
	}
	// An item without a base cannot gain one later either.
	plain := mk("b1-plain", nil, "")
	if err := c.Create(ctx, plain); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Delete(ctx, plain) })
	plain.Spec.Base, plain.Spec.Revision = &factoryv1.WorkItemBase{Repository: "app", Kind: "branch", Branch: "x"}, b1BranchTip
	if err := c.Update(ctx, plain); err == nil || !strings.Contains(err.Error(), "spec.base is immutable") {
		t.Fatalf("adding a base: %v", err)
	}
}

// AC-B1-2: POST /api/v1/workitems with a pull request base resolves the open, same-repository pull request through the
// repository's host and creates the item with spec.base and spec.revision = the pull request's head.
func TestAC_B1_2_CreateFromAPullRequest(t *testing.T) {
	base, c := b1Handler(t)
	code, body := uiPostJSON(t, base, "/api/v1/workitems", `{"title":"Follow PR","repositoryRefs":["app"],"base":{"repository":"app","kind":"pullRequest","pullRequest":12}}`)
	if code != http.StatusCreated {
		t.Fatalf("create = %d %s", code, body)
	}
	items := workItems(t, c)
	if len(items) != 1 {
		t.Fatalf("items = %d", len(items))
	}
	it := items[0]
	if it.Spec.Revision != b1PRHead || it.Spec.Base == nil || it.Spec.Base.PullRequest != 12 || it.Spec.Base.Kind != "pullRequest" || it.Spec.SourceRef.Name != "manual" {
		t.Fatalf("spec = %+v", it.Spec)
	}
	var summary ui.ItemSummary
	_ = json.Unmarshal(body, &summary)
	if summary.Base == nil || summary.Revision != b1PRHead {
		t.Fatalf("summary = %s", body)
	}
}

// AC-B1-3: an unusable base refuses the creation with the reason and creates nothing: a closed, unknown or fork pull
// request, a missing branch or commit, a repository not among the item's, a repository on no forge.
func TestAC_B1_3_UnusableBaseCreatesNothing(t *testing.T) {
	base, c := b1Handler(t)
	cases := map[string]string{
		`{"repository":"app","kind":"pullRequest","pullRequest":13}`:  "is closed",
		`{"repository":"app","kind":"pullRequest","pullRequest":99}`:  "not found",
		`{"repository":"app","kind":"pullRequest","pullRequest":14}`:  "fork",
		`{"repository":"app","kind":"branch","branch":"gone"}`:        `branch "gone" was not found`,
		`{"repository":"app","kind":"commit","commit":"deadbee"}`:     `commit "deadbee" was not found`,
		`{"repository":"glapp","kind":"pullRequest","pullRequest":7}`: "is merged",
		`{"repository":"glapp","kind":"pullRequest","pullRequest":6}`: "fork",
		`{"repository":"other","kind":"branch","branch":"x"}`:         "must be one of the item's repositories",
		`{"repository":"local","kind":"branch","branch":"x"}`:         "not hosted on a forge",
		`{"repository":"app","kind":"pullRequest","pullRequest":0}`:   "positive number",
		`{"repository":"app","kind":"tag","branch":"x"}`:              "unknown base kind",
	}
	for b, want := range cases {
		repo := "app"
		if strings.Contains(b, `"glapp"`) {
			repo = "glapp"
		} else if strings.Contains(b, `"local"`) {
			repo = "local"
		}
		code, body := uiPostJSON(t, base, "/api/v1/workitems", fmt.Sprintf(`{"title":"t","repositoryRefs":[%q],"base":%s}`, repo, b))
		if code != http.StatusBadRequest || !strings.Contains(string(body), want) {
			t.Fatalf("%s: %d %s, want 400 %q", b, code, body, want)
		}
	}
	if code, body := uiPostJSON(t, base, "/api/v1/workitems", `{"title":"t","repositoryRefs":["app"],"revision":"abc","base":{"repository":"app","kind":"branch","branch":"feat/x"}}`); code != http.StatusBadRequest || !strings.Contains(string(body), "not both") {
		t.Fatalf("revision and base: %d %s", code, body)
	}
	if n := len(workItems(t, c)); n != 0 {
		t.Fatalf("%d items were created", n)
	}
}

// AC-B1-4: a branch base pins the branch's tip and a commit base the full commit, on GitHub and GitLab, and a GitLab
// merge request pins its head; the read-only base preview resolves a base without creating anything.
func TestAC_B1_4_BranchCommitAndGitLabBases(t *testing.T) {
	base, c := b1Handler(t)
	cases := []struct{ repo, base, want string }{
		{"app", `{"repository":"app","kind":"branch","branch":"feat/x"}`, b1BranchTip},
		{"app", `{"repository":"app","kind":"commit","commit":"3333333"}`, b1CommitFull},
		{"glapp", `{"repository":"glapp","kind":"pullRequest","pullRequest":5}`, b1PRHead},
		{"glapp", `{"repository":"glapp","kind":"branch","branch":"feat/x"}`, b1BranchTip},
		{"glapp", `{"repository":"glapp","kind":"commit","commit":"3333333"}`, b1CommitFull},
	}
	for _, tc := range cases {
		code, body := uiPostJSON(t, base, "/api/v1/workitems", fmt.Sprintf(`{"title":"t","repositoryRefs":[%q],"base":%s}`, tc.repo, tc.base))
		var s ui.ItemSummary
		_ = json.Unmarshal(body, &s)
		if code != http.StatusCreated || s.Revision != tc.want {
			t.Fatalf("%s: %d %s", tc.base, code, body)
		}
	}
	before := len(workItems(t, c))
	code, body := uiGet(t, base, "/api/v1/base-preview?repository=app&kind=pullRequest&pullRequest=12")
	if code != http.StatusOK || !strings.Contains(string(body), b1PRHead) || !strings.Contains(string(body), "Add retries") {
		t.Fatalf("preview = %d %s", code, body)
	}
	if code, body := uiGet(t, base, "/api/v1/base-preview?repository=app&kind=pullRequest&pullRequest=13"); code != http.StatusBadRequest || !strings.Contains(string(body), "closed") {
		t.Fatalf("refused preview = %d %s", code, body)
	}
	if len(workItems(t, c)) != before {
		t.Fatal("the preview created an item")
	}
}

// b1ContextRig is an item based on base, in a one-stage workflow whose step declares base-context, with the hosts
// wired as the composition root wires them.
func b1ContextRig(t *testing.T, base *factoryv1.WorkItemBase, revision string, ghHandler http.Handler) (*m4Rig, *runtimepkg.Fake) {
	t.Helper()
	srv := httptest.NewServer(ghHandler)
	t.Cleanup(srv.Close)
	wf := workflowOf("based-wf", stage("plan", func(s *factoryv1.StageSpec) {
		s.Steps = []factoryv1.StageStepSpec{{Name: "plan", AgentRef: &factoryv1.LocalRef{Name: "planner"}, Inputs: []string{"signal", source.BaseContextType}}}
	}))
	item := itemWithRepos("item-1", "based-wf", "repo-a")
	item.Spec.Revision, item.Spec.Base = revision, base
	rig := newM4Rig(t, &checks.FakeExecutor{}, wf, item)
	reg := source.NewRegistry()
	prs := source.GitHubPullRequests{GitHub: &source.GitHub{BaseURL: srv.URL}}
	reg.Register("github", prs, prs)
	reg.RegisterPullRequestContext("github", prs)
	reg.RegisterBaseLog("github", prs)
	hosts := source.NewRepositoryHosts(&repository.MemoryResolver{Repos: map[string]repository.Repository{"repo-a": {Name: "repo-a", GitURL: srv.URL + "/acme/app.git"}}})
	hosts.Register("github", source.GitHubHost{APIBase: srv.URL})
	rig.ar.Produced.Hosts, rig.ar.Produced.PRContexts, rig.ar.Produced.BaseLogs = hosts, reg, reg
	fake := runtimepkg.NewFake()
	fake.Done = true
	fake.Result = runtimepkg.RunResult{Status: runtimepkg.RunSucceeded}
	rig.ar.Provider = fake
	return rig, fake
}

func deliveredInput(t *testing.T, fake *runtimepkg.Fake, run, typ string) string {
	t.Helper()
	spec, ok := fake.Spec("default", "item-1", run)
	if !ok {
		t.Fatalf("run %s was not started", run)
	}
	for _, in := range spec.Inputs {
		if in.Type == typ {
			return in.Content
		}
	}
	return ""
}

func artifactsOfType(t *testing.T, rig *m4Rig, typ string) []factoryv1.Artifact {
	var out []factoryv1.Artifact
	for _, a := range listArtifacts(t, rig.c) {
		if a.Spec.ArtifactTypeRef.Name == typ {
			out = append(out, a)
		}
	}
	return out
}

// AC-B1-5: an item based on a pull request gets a base-context input with the pull request's context (the pr-context
// shape) at the pinned commit, recorded once per round.
func TestAC_B1_5_PullRequestBaseContext(t *testing.T) {
	gh := &fakePRGitHub{}
	rig, fake := b1ContextRig(t, &factoryv1.WorkItemBase{Repository: "repo-a", Kind: "pullRequest", PullRequest: 7}, c20Revision, gh.handler(t))
	driveM4(t, rig, "item-1", false, runsWithInputs(t, rig, 1))
	run := listAgentRuns(t, rig.c)[0]
	var got struct {
		Kind               string            `json:"kind"`
		PullRequest        int64             `json:"pullRequest"`
		Commit             string            `json:"commit"`
		PullRequestContext *source.PRContext `json:"pullRequestContext"`
	}
	content := deliveredInput(t, fake, run.Name, source.BaseContextType)
	if err := json.Unmarshal([]byte(content), &got); err != nil {
		t.Fatalf("base-context: %v %q", err, content)
	}
	if got.Kind != "pullRequest" || got.PullRequest != 7 || got.Commit != c20Revision || got.PullRequestContext == nil ||
		got.PullRequestContext.Revision != c20Revision || len(got.PullRequestContext.Reviews) != 4 {
		t.Fatalf("base-context = %s", content)
	}
	a := artifactsOfType(t, rig, source.BaseContextType)
	if len(a) != 1 || a[0].Name != "item-1-base-context-r1" || gh.calls.Load() != 1 {
		t.Fatalf("artifacts = %d calls = %d", len(a), gh.calls.Load())
	}
}

// AC-B1-6: an item based on a branch or a commit gets a base-context input naming the base and the pinned commit, with
// the commits since the default branch, bounded (the newest kept, truncated marked).
func TestAC_B1_6_BranchBaseContextLog(t *testing.T) {
	rig, fake := b1ContextRig(t, &factoryv1.WorkItemBase{Repository: "repo-a", Kind: "branch", Branch: "feat/x"}, b1BranchTip, &fakeBaseGitHub{})
	driveM4(t, rig, "item-1", false, runsWithInputs(t, rig, 1))
	content := deliveredInput(t, fake, listAgentRuns(t, rig.c)[0].Name, source.BaseContextType)
	var got struct {
		Kind, Branch, Commit string
		Log                  source.BaseLog
	}
	if err := json.Unmarshal([]byte(content), &got); err != nil {
		t.Fatal(err, content)
	}
	if got.Kind != "branch" || got.Branch != "feat/x" || got.Commit != b1BranchTip || got.Log.DefaultBranch != "main" ||
		len(got.Log.Commits) != source.MaxBaseCommits || !got.Log.Truncated || got.Log.Commits[0].Subject != "change 5" || got.Log.Commits[0].Author != "ann" {
		t.Fatalf("base-context = %s", content)
	}
}

// AC-B1-7: an item without a base whose stage declares base-context gets no artifact and no missing-input condition.
func TestAC_B1_7_NoBaseNoNoise(t *testing.T) {
	gh := &fakeBaseGitHub{}
	rig, fake := b1ContextRig(t, nil, "", gh)
	driveM4(t, rig, "item-1", false, runsWithInputs(t, rig, 1))
	run := listAgentRuns(t, rig.c)[0]
	if deliveredInput(t, fake, run.Name, source.BaseContextType) != "" || len(artifactsOfType(t, rig, source.BaseContextType)) != 0 {
		t.Fatal("an item without a base got a base-context")
	}
	if c := meta.FindStatusCondition(listAgentRuns(t, rig.c)[0].Status.Conditions, "Inputs"); c != nil && strings.Contains(c.Message, source.BaseContextType) {
		t.Fatalf("missing-input noise: %s", c.Message)
	}
	if gh.calls.Load() != 0 {
		t.Fatal("the forge was read for an item without a base")
	}
}

// AC-B1-9: a based item's spec.revision can still be moved (the re-review/re-pin path) while its base stays as it was.
func TestAC_B1_9_BasedItemRevisionStaysUpdatable(t *testing.T) {
	c := definitionClient(t)
	ctx := context.Background()
	item := &factoryv1.WorkItem{ObjectMeta: metav1.ObjectMeta{Name: "b1-repin", Namespace: "default"}, Spec: factoryv1.WorkItemSpec{
		Title: "t", SourceRef: factoryv1.LocalRef{Name: "manual"}, RepositoryRefs: []factoryv1.LocalRef{{Name: "app"}}, Revision: b1PRHead,
		Base: &factoryv1.WorkItemBase{Repository: "app", Kind: "pullRequest", PullRequest: 12}}}
	if err := c.Create(ctx, item); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Delete(ctx, item) })
	patch := client.MergeFrom(item.DeepCopy())
	item.Spec.Revision = b1BranchTip
	item.Spec.Restart = &factoryv1.RestartRequest{ID: "repin"}
	if err := c.Patch(ctx, item, patch); err != nil {
		t.Fatalf("moving the revision: %v", err)
	}
	var fresh factoryv1.WorkItem
	if err := c.Get(ctx, client.ObjectKeyFromObject(item), &fresh); err != nil {
		t.Fatal(err)
	}
	if fresh.Spec.Revision != b1BranchTip || fresh.Spec.Base == nil || fresh.Spec.Base.PullRequest != 12 {
		t.Fatalf("spec = %+v", fresh.Spec)
	}
	// Clearing the revision of a based item is refused: the pin cannot silently disappear.
	fresh.Spec.Revision = ""
	if err := c.Update(ctx, &fresh); err == nil || !strings.Contains(err.Error(), "spec.base requires spec.revision") {
		t.Fatalf("clearing the revision: %v", err)
	}
}

// AC-B1-10: an item with a base whose forge read fails gets no base-context and the input is reported missing.
func TestAC_B1_10_FailedBaseReadIsMissing(t *testing.T) {
	rig, fake := b1ContextRig(t, &factoryv1.WorkItemBase{Repository: "repo-a", Kind: "pullRequest", PullRequest: 7}, c20Revision, (&fakePRGitHub{fail: true}).handler(t))
	driveM4(t, rig, "item-1", false, runsWithInputs(t, rig, 1))
	run := listAgentRuns(t, rig.c)[0]
	if deliveredInput(t, fake, run.Name, source.BaseContextType) != "" {
		t.Fatal("a base-context was delivered although the read failed")
	}
	if c := meta.FindStatusCondition(listAgentRuns(t, rig.c)[0].Status.Conditions, "Inputs"); c == nil || !strings.Contains(c.Message, source.BaseContextType) {
		t.Fatalf("missing input not recorded: %+v", c)
	}
}
