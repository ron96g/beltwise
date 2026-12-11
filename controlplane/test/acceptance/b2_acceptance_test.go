// Acceptance tests for B2 — follow-up items from a review (ADR-0221): the follow-up route, provenance, the origin's
// follow-up list and the origin-review input. Registry: acceptance/criteria.yaml.
package acceptance

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/checks"
	"github.com/ron96g/beltwise/controlplane/internal/controller"
	runtimepkg "github.com/ron96g/beltwise/controlplane/internal/runtime"
	"github.com/ron96g/beltwise/controlplane/internal/source"
	"github.com/ron96g/beltwise/controlplane/internal/transcript"
	"github.com/ron96g/beltwise/controlplane/internal/ui"
)

// b2Origin is a reviewed change request's item: synced from a pull request source, pinned, with status of its own.
func b2Origin(name, pr string) *factoryv1.WorkItem {
	return &factoryv1.WorkItem{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default", UID: types.UID("uid-" + name)},
		Spec: factoryv1.WorkItemSpec{Title: "Review acme/app#" + pr, SourceRef: factoryv1.LocalRef{Name: "app-prs"},
			ExternalRef: &factoryv1.ExternalRef{ID: pr, URL: "https://github.com/acme/app/pull/" + pr}, WorkflowRef: &factoryv1.LocalRef{Name: "pr-review"},
			RepositoryRefs: []factoryv1.LocalRef{{Name: "app"}}, Revision: "old"},
		Status: factoryv1.WorkItemStatus{Phase: factoryv1.WorkItemDone, Stage: "publish", Round: 3},
	}
}

func b2Handler(t *testing.T, objs ...client.Object) (string, client.Client) {
	t.Helper()
	bases, reg, hosts, _ := b1Forges(t)
	reg.Register("github-pr", nil, nil)
	reg.RegisterChangeRequestSource("github-pr")
	reg.Register("gitlab", nil, nil)
	reg.RegisterChangeRequestSource("gitlab-mr")
	sources := &source.MemoryResolver{Sources: map[string]source.Source{
		"app-prs":    {Name: "app-prs", Type: "github-pr", Connection: source.Connection{Repo: "acme/app"}},
		"app-issues": {Name: "app-issues", Type: "github", Connection: source.Connection{Repo: "acme/app"}},
		"gl-issues":  {Name: "gl-issues", Type: "gitlab", Connection: source.Connection{Repo: "grp/app"}},
		"gl-mrs":     {Name: "gl-mrs", Type: "gitlab-mr", Connection: source.Connection{Repo: "grp/app"}},
	}}
	all := append(b1Repos(), objs...)
	for _, wf := range []string{"factory-plan", "pr-review", "other"} {
		all = append(all, &factoryv1.Workflow{ObjectMeta: metav1.ObjectMeta{Name: wf, Namespace: "default"}})
	}
	c := testClient(t, testScheme(t), all...)
	return uiServer(t, &ui.Handler{Client: c, Recorder: transcript.NewMemory(), Namespace: "default", Bases: bases,
		FollowUps: &ui.FollowUps{Client: c, Bases: bases, Origins: source.ChangeRequestOrigins{Sources: sources, Types: reg, Hosts: hosts}}}), c
}

func followUpsOf(t *testing.T, c client.Client, origin string) []factoryv1.WorkItem {
	var out []factoryv1.WorkItem
	for _, it := range workItems(t, c) {
		if it.Spec.Origin != nil && it.Spec.Origin.WorkItemRef.Name == origin {
			out = append(out, it)
		}
	}
	return out
}

// AC-B2-1: POST /api/v1/workitems/{name}/follow-ups creates an independent manual item based on the change request the
// origin reviewed (spec.base pullRequest, pinned at its head), with spec.origin and the origin-uid label, no owner
// reference and nothing of the origin's status or source identity; factory-plan by default, a chosen workflow honoured.
func TestAC_B2_1_CreateFollowUp(t *testing.T) {
	base, c := b2Handler(t, b2Origin("review-12", "12"))
	code, body := uiPostJSON(t, base, "/api/v1/workitems/review-12/follow-ups", ``)
	if code != http.StatusCreated {
		t.Fatalf("follow-up = %d %s", code, body)
	}
	fus := followUpsOf(t, c, "review-12")
	if len(fus) != 1 {
		t.Fatalf("follow-ups = %d", len(fus))
	}
	f := fus[0]
	if f.Spec.SourceRef.Name != "manual" || f.Spec.ExternalRef != nil || f.Spec.WorkflowRef == nil || f.Spec.WorkflowRef.Name != "factory-plan" ||
		f.Spec.Base == nil || f.Spec.Base.Kind != "pullRequest" || f.Spec.Base.PullRequest != 12 || f.Spec.Base.Repository != "app" ||
		f.Spec.Revision != b1PRHead || len(f.Spec.RepositoryRefs) != 1 || !strings.HasPrefix(f.Spec.Title, "Follow-up: Review acme/app#12") {
		t.Fatalf("spec = %+v", f.Spec)
	}
	if f.Labels[factoryv1.OriginUIDLabel] != "uid-review-12" || len(f.OwnerReferences) != 0 || f.Status.Phase != "" || f.Status.Round != 0 {
		t.Fatalf("meta/status = %+v %+v", f.ObjectMeta, f.Status)
	}
	code, body = uiPostJSON(t, base, "/api/v1/workitems/review-12/follow-ups", `{"title":"Fix the retry loop","workflowRef":"other"}`)
	if code != http.StatusCreated || len(followUpsOf(t, c, "review-12")) != 2 {
		t.Fatalf("second follow-up = %d %s", code, body)
	}
	var s ui.ItemSummary
	_ = json.Unmarshal(body, &s)
	if s.Title != "Fix the retry loop" || s.WorkflowRef.Name != "other" || s.Origin == nil || s.Origin.Name != "review-12" {
		t.Fatalf("summary = %s", body)
	}
}

// AC-B2-2: the route refuses what cannot be followed up and creates nothing: an unknown origin (404), an origin that
// reviewed no change request (400), a change request that is no longer open (400); it is POST-only and 503 unwired.
func TestAC_B2_2_FollowUpRefusals(t *testing.T) {
	issue := b2Origin("issue-1", "12")
	issue.Spec.ExternalRef = nil
	base, c := b2Handler(t, issue, b2Origin("review-13", "13"))
	for path, want := range map[string]int{
		"/api/v1/workitems/missing/follow-ups":   http.StatusNotFound,
		"/api/v1/workitems/issue-1/follow-ups":   http.StatusBadRequest,
		"/api/v1/workitems/review-13/follow-ups": http.StatusBadRequest,
	} {
		if code, body := uiPostJSON(t, base, path, `{}`); code != want {
			t.Fatalf("%s = %d %s, want %d", path, code, body, want)
		}
	}
	if _, body := uiPostJSON(t, base, "/api/v1/workitems/review-13/follow-ups", `{}`); !strings.Contains(string(body), "closed") {
		t.Fatalf("closed PR reason = %s", body)
	}
	if code, _ := uiGet(t, base, "/api/v1/workitems/review-13/follow-ups"); code != http.StatusMethodNotAllowed {
		t.Fatalf("GET = %d", code)
	}
	if n := len(workItems(t, c)); n != 2 {
		t.Fatalf("items = %d, want only the two origins", n)
	}
	unwired := uiServer(t, &ui.Handler{Client: c, Namespace: "default"})
	if code, _ := uiPostJSON(t, unwired, "/api/v1/workitems/review-13/follow-ups", `{}`); code != http.StatusServiceUnavailable {
		t.Fatalf("unwired = %d", code)
	}
}

// AC-B2-3: the origin's detail lists its follow-ups (by the origin-uid label) and a follow-up's detail names its
// origin and its base.
func TestAC_B2_3_DetailShowsLineage(t *testing.T) {
	base, _ := b2Handler(t, b2Origin("review-12", "12"))
	_, body := uiPostJSON(t, base, "/api/v1/workitems/review-12/follow-ups", `{}`)
	var created ui.ItemSummary
	_ = json.Unmarshal(body, &created)
	code, body := uiGet(t, base, "/api/v1/workitems/review-12")
	var origin ui.ItemDetail
	_ = json.Unmarshal(body, &origin)
	if code != http.StatusOK || len(origin.FollowUps) != 1 || origin.FollowUps[0].Name != created.Name {
		t.Fatalf("origin detail = %d %+v", code, origin.FollowUps)
	}
	_, body = uiGet(t, base, "/api/v1/workitems/"+created.Name)
	var fu ui.ItemDetail
	_ = json.Unmarshal(body, &fu)
	if fu.Item.Origin == nil || fu.Item.Origin.Name != "review-12" || fu.Item.Base == nil || fu.Item.Base.PullRequest != 12 || fu.Item.Revision != b1PRHead {
		t.Fatalf("follow-up detail = %+v", fu.Item)
	}
}

func b2ReviewArtifact(name, content string, superseded bool) *factoryv1.Artifact {
	a := artifactOf("review-12", name, "pr-review-report", content)
	a.Namespace = "default"
	if superseded {
		a.Labels = map[string]string{factoryv1.ArtifactSupersededLabel: "true"}
	}
	return a
}

// b2Rig is a follow-up (or a plain item) whose step declares origin-review.
func b2Rig(t *testing.T, origin bool, objs ...client.Object) (*m4Rig, *runtimepkg.Fake) {
	t.Helper()
	wf := workflowOf("fu-wf", stage("plan", func(s *factoryv1.StageSpec) {
		s.Steps = []factoryv1.StageStepSpec{{Name: "plan", AgentRef: &factoryv1.LocalRef{Name: "planner"}, Inputs: []string{"signal", controller.OriginReviewType}}}
	}))
	item := itemWithRepos("item-1", "fu-wf", "repo-a")
	if origin {
		item.Spec.Origin = &factoryv1.WorkItemOrigin{WorkItemRef: factoryv1.LocalRef{Name: "review-12"}}
	}
	rig := newM4Rig(t, &checks.FakeExecutor{}, append([]client.Object{wf, item, b2Origin("review-12", "12")}, objs...)...)
	fake := runtimepkg.NewFake()
	fake.Done = true
	fake.Result = runtimepkg.RunResult{Status: runtimepkg.RunSucceeded}
	rig.ar.Provider = fake
	return rig, fake
}

func inputsCondition(t *testing.T, rig *m4Rig) string {
	if c := meta.FindStatusCondition(listAgentRuns(t, rig.c)[0].Status.Conditions, "Inputs"); c != nil {
		return c.Message
	}
	return ""
}

// AC-B2-4: a follow-up's run declaring origin-review receives the origin's newest live review report (never a
// superseded one), recorded once per round as the follow-up's own artifact.
func TestAC_B2_4_OriginReviewInput(t *testing.T) {
	rig, fake := b2Rig(t, true,
		b2ReviewArtifact("review-12-old", `{"verdict":"accepted"}`, true),
		b2ReviewArtifact("review-12-report", `{"verdict":"rejected","findings":[{"title":"retry loop never ends"}]}`, false))
	driveM4(t, rig, "item-1", false, runsWithInputs(t, rig, 1))
	content := deliveredInput(t, fake, listAgentRuns(t, rig.c)[0].Name, controller.OriginReviewType)
	var got struct {
		Origin, ArtifactType, Artifact string
		Report                         map[string]any
	}
	if err := json.Unmarshal([]byte(content), &got); err != nil {
		t.Fatal(err, content)
	}
	if got.Origin != "review-12" || got.ArtifactType != "pr-review-report" || got.Artifact != "review-12-report" || got.Report["verdict"] != "rejected" {
		t.Fatalf("origin-review = %s", content)
	}
	a := artifactsOfType(t, rig, controller.OriginReviewType)
	if len(a) != 1 || a[0].Name != "item-1-origin-review-r1" || a[0].Spec.WorkItemRef.Name != "item-1" {
		t.Fatalf("artifacts = %+v", a)
	}
}

// AC-B2-5: an item without an origin gets no origin-review and no missing-input noise; a follow-up whose origin has no
// live review report gets none either, reported as a missing input (never fabricated).
func TestAC_B2_5_NoOriginNoNoise(t *testing.T) {
	rig, fake := b2Rig(t, false, b2ReviewArtifact("review-12-report", `{"verdict":"rejected"}`, false))
	driveM4(t, rig, "item-1", false, runsWithInputs(t, rig, 1))
	if deliveredInput(t, fake, listAgentRuns(t, rig.c)[0].Name, controller.OriginReviewType) != "" || strings.Contains(inputsCondition(t, rig), controller.OriginReviewType) {
		t.Fatal("an item without an origin got an origin-review or noise")
	}
	rig, fake = b2Rig(t, true)
	driveM4(t, rig, "item-1", false, runsWithInputs(t, rig, 1))
	if deliveredInput(t, fake, listAgentRuns(t, rig.c)[0].Name, controller.OriginReviewType) != "" || !strings.Contains(inputsCondition(t, rig), controller.OriginReviewType) {
		t.Fatalf("missing origin review: condition = %q", inputsCondition(t, rig))
	}
}

// AC-B2-6: spec.origin is immutable: it cannot be changed, removed or added after creation.
func TestAC_B2_6_OriginIsImmutable(t *testing.T) {
	c := definitionClient(t)
	ctx := context.Background()
	item := &factoryv1.WorkItem{ObjectMeta: metav1.ObjectMeta{Name: "b2-fu", Namespace: "default"}, Spec: factoryv1.WorkItemSpec{
		Title: "fu", SourceRef: factoryv1.LocalRef{Name: "manual"}, Origin: &factoryv1.WorkItemOrigin{WorkItemRef: factoryv1.LocalRef{Name: "review-12"}}}}
	if err := c.Create(ctx, item); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Delete(ctx, item) })
	item.Spec.Origin.WorkItemRef.Name = "other"
	if err := c.Update(ctx, item); err == nil || !strings.Contains(err.Error(), "spec.origin is immutable") {
		t.Fatalf("change: %v", err)
	}
	var fresh factoryv1.WorkItem
	_ = c.Get(ctx, client.ObjectKeyFromObject(item), &fresh)
	fresh.Spec.Origin = nil
	if err := c.Update(ctx, &fresh); err == nil || !strings.Contains(err.Error(), "spec.origin is immutable") {
		t.Fatalf("remove: %v", err)
	}
	other := &factoryv1.WorkItem{ObjectMeta: metav1.ObjectMeta{Name: "b2-ns", Namespace: "default"}, Spec: factoryv1.WorkItemSpec{
		Title: "fu", SourceRef: factoryv1.LocalRef{Name: "manual"}, Origin: &factoryv1.WorkItemOrigin{WorkItemRef: factoryv1.LocalRef{Name: "r", Namespace: "elsewhere"}}}}
	if err := c.Create(ctx, other); err == nil || !strings.Contains(err.Error(), "namespace is not allowed") {
		t.Fatalf("cross-namespace origin: %v", err)
	}
	plain := &factoryv1.WorkItem{ObjectMeta: metav1.ObjectMeta{Name: "b2-plain", Namespace: "default"}, Spec: factoryv1.WorkItemSpec{Title: "p", SourceRef: factoryv1.LocalRef{Name: "manual"}}}
	if err := c.Create(ctx, plain); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Delete(ctx, plain) })
	plain.Spec.Origin = &factoryv1.WorkItemOrigin{WorkItemRef: factoryv1.LocalRef{Name: "review-12"}}
	if err := c.Update(ctx, plain); err == nil || !strings.Contains(err.Error(), "spec.origin is immutable") {
		t.Fatalf("add: %v", err)
	}
}

// AC-B2-8: whether an origin reviewed a change request is decided by its Source's registered type, never by a numeric
// external id: items synced from a GitHub issue source and from a GitLab issue source are refused with 400.
func TestAC_B2_8_IssueOriginsAreRefused(t *testing.T) {
	gh := b2Origin("gh-issue", "12")
	gh.Spec.SourceRef.Name = "app-issues"
	gl := b2Origin("gl-issue", "5")
	gl.Spec.SourceRef.Name = "gl-issues"
	gl.Spec.RepositoryRefs = []factoryv1.LocalRef{{Name: "glapp"}}
	base, c := b2Handler(t, gh, gl)
	for _, name := range []string{"gh-issue", "gl-issue"} {
		code, body := uiPostJSON(t, base, "/api/v1/workitems/"+name+"/follow-ups", `{}`)
		if code != http.StatusBadRequest || !strings.Contains(string(body), "does not deliver change requests") {
			t.Fatalf("%s: %d %s", name, code, body)
		}
	}
	if n := len(workItems(t, c)); n != 2 {
		t.Fatalf("items = %d", n)
	}
}

// AC-B2-9: a multi-repository origin's follow-up is based on the repository hosted at its Source's project (not the
// first listed); when several match, it is refused as ambiguous.
func TestAC_B2_9_RepositoryMatchesTheSource(t *testing.T) {
	multi := b2Origin("multi", "12")
	multi.Spec.RepositoryRefs = []factoryv1.LocalRef{{Name: "glapp"}, {Name: "app"}}
	ambiguous := b2Origin("ambiguous", "12")
	ambiguous.Spec.RepositoryRefs = []factoryv1.LocalRef{{Name: "app"}, {Name: "app2"}}
	mr := b2Origin("gl-mr", "5")
	mr.Spec.SourceRef.Name = "gl-mrs"
	mr.Spec.RepositoryRefs = []factoryv1.LocalRef{{Name: "app"}, {Name: "glapp"}}
	base, c := b2Handler(t, multi, ambiguous, mr)
	for origin, repo := range map[string]string{"multi": "app", "gl-mr": "glapp"} {
		if code, body := uiPostJSON(t, base, "/api/v1/workitems/"+origin+"/follow-ups", `{}`); code != http.StatusCreated {
			t.Fatalf("%s: %d %s", origin, code, body)
		}
		fus := followUpsOf(t, c, origin)
		if len(fus) != 1 || fus[0].Spec.Base.Repository != repo || fus[0].Spec.Revision != b1PRHead {
			t.Fatalf("%s: follow-ups = %+v", origin, fus)
		}
	}
	code, body := uiPostJSON(t, base, "/api/v1/workitems/ambiguous/follow-ups", `{}`)
	if code != http.StatusBadRequest || !strings.Contains(string(body), "ambiguous") || len(followUpsOf(t, c, "ambiguous")) != 0 {
		t.Fatalf("ambiguous: %d %s", code, body)
	}
}
