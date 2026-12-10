// Acceptance tests for C15 — no human stop per Unit; manual obligations go to code review and the PR (ADR-0153).
// Registry: acceptance/criteria.yaml.
package acceptance

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/controller"
	"github.com/ron96g/beltwise/controlplane/internal/ingest"
	"github.com/ron96g/beltwise/controlplane/internal/mcp"
	"github.com/ron96g/beltwise/controlplane/internal/outbox"
	"github.com/ron96g/beltwise/controlplane/internal/planvalidate"
	"github.com/ron96g/beltwise/controlplane/internal/source"
	"github.com/ron96g/beltwise/controlplane/internal/tokens"
	"github.com/ron96g/beltwise/controlplane/internal/tools"
	"github.com/ron96g/beltwise/controlplane/internal/transcript"
	"github.com/ron96g/beltwise/controlplane/internal/ui"
)

const c15Units = `{"units":[{"id":"U1","title":"Scope the cache","obligations":[
 {"id":"O1","description":"it builds","checks":["repo-a/unit-tests"]},
 {"id":"O2","description":"values documented","manual":{"reviewFocus":"manager.yaml resource values","review":"MR1"}}]}]}`

const c15Plan = `{"criteria":[{"id":"AC1","description":"The manager's resources are sized for the cache","checks":[],"manualReviews":["MR1"]}],` +
	`"checks":["repo-a/unit-tests"],"manualReview":[{"id":"MR1","focus":"resource values","criteria":["AC1"]}]}`

func artifactOf(item, name, typ, content string) *factoryv1.Artifact {
	return &factoryv1.Artifact{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"},
		Spec: factoryv1.ArtifactSpec{WorkItemRef: factoryv1.LocalRef{Name: item}, Stage: "plan", ArtifactTypeRef: factoryv1.LocalRef{Name: typ}, Content: content}}
}

// AC-C15-2: publish refuses a code-review-report that does not assess every manual obligation of the item (and one
// that assesses an unknown obligation); assessing each with a verdict and evidence is accepted.
func TestAC_C15_2_CodeReviewAssessesEveryManualObligation(t *testing.T) {
	run := planRun("run-1", "code-review")
	run.Spec.Outputs = []string{"code-review-report"}
	c := testClient(t, testScheme(t), artifactTypeResource(t, "code-review-report"), planItem("item-1"), run,
		artifactOf("item-1", "u", "units-of-work", c15Units), artifactOf("item-1", "v", "validation-plan", c15Plan))
	issuer := tokens.NewIssuer()
	surface := tools.NewSurface(transcript.NewMemory())
	v := &planvalidate.Validator{Client: c}
	surface.Register(tools.PublishArtifactDescriptor(), (&tools.ArtifactPublisher{Client: c, Types: artifactResolver(c), Namespace: "default",
		Validators: map[string]tools.ArtifactValidator{"code-review-report": v}}).Tool())
	srv := &mcp.Server{Verifier: issuer, Surface: surface}
	base := `{"verdict":"approve","summary":"The candidate implements the approved plan.","findings":[]`
	got, _ := callTool(t, srv, issuer, "run-1", "publish_artifact", publishPlan("code-review-report", base+`}`))
	if got["accepted"] != false || !strings.Contains(toJSON(got), "manual obligation U1/O2") {
		t.Fatalf("unassessed = %s", toJSON(got))
	}
	unknown := base + `,"obligations":[{"unit":"U1","obligation":"O2","verdict":"met","evidence":["config/manager.yaml"]},{"unit":"U9","obligation":"O1","verdict":"met","evidence":[]}]}`
	if got, _ = callTool(t, srv, issuer, "run-1", "publish_artifact", publishPlan("code-review-report", unknown)); got["accepted"] != false {
		t.Fatalf("unknown obligation = %s", toJSON(got))
	}
	ok := base + `,"obligations":[{"unit":"U1","obligation":"O2","verdict":"met","evidence":["config/manager.yaml"]}]}`
	if got, _ = callTool(t, srv, issuer, "run-1", "publish_artifact", publishPlan("code-review-report", ok)); got["accepted"] != true {
		t.Fatalf("assessed = %s", toJSON(got))
	}
}

// AC-C15-4: the draft pull request's body carries a Reviewer checklist — one unchecked task per manual obligation with
// its review focus and criterion, the AI code review's verdict and the human decisions — delivered through the outbox.
func TestAC_C15_4_PullRequestCarriesTheReviewerChecklist(t *testing.T) {
	bundle, _ := m4Bundle(t)
	scheme := testScheme(t)
	workflow := workflowOf("publish",
		stage("implement", func(s *factoryv1.StageSpec) { s.AgentRef = &factoryv1.LocalRef{Name: "developer"} }),
		stage("ship", func(s *factoryv1.StageSpec) {
			s.Publish = &factoryv1.PublishSpec{Effects: []factoryv1.PublishEffectSpec{{Type: "pullRequest", Draft: true}}}
		}),
	)
	item := itemOf("item-1", "publish")
	item.Spec.SourceRef = factoryv1.LocalRef{Name: "github-issues"}
	decided := &factoryv1.Clarification{ObjectMeta: metav1.ObjectMeta{Name: "item-1-plan-decisions-r1", Namespace: "default"},
		Spec: factoryv1.ClarificationSpec{WorkItemRef: factoryv1.LocalRef{Name: "item-1"}, Stage: "plan",
			Decisions:       []factoryv1.DecisionQuestion{{ID: "D1", Question: "Where are the values set?"}},
			DecisionAnswers: []factoryv1.DecisionAnswer{{DecisionID: "D1", Choice: "manager.yaml"}}}}
	review := `{"verdict":"approve","summary":"The candidate implements the approved plan.","findings":[],` +
		`"obligations":[{"unit":"U1","obligation":"O2","verdict":"met","evidence":["config/manager/manager.yaml"]}]}`
	c := testClient(t, scheme, workflow, item, decided, artifactOf("item-1", "u", "units-of-work", c15Units),
		artifactOf("item-1", "v", "validation-plan", c15Plan), artifactOf("item-1", "r", "code-review-report", review))
	store := &outbox.StoreOutbox{Client: c}
	wi := &controller.WorkItemReconciler{Client: c, Scheme: scheme, Outbox: store,
		Sources: &source.MemoryResolver{Sources: map[string]source.Source{"github-issues": {Name: "github-issues", Type: "github"}}}}
	ar := &controller.AgentRunReconciler{Client: c, Scheme: scheme, Provider: fakeWithExport(bundle), Ingestor: &ingest.GitBundleIngest{Root: t.TempDir()}}
	drive(t, wi, ar, c, "item-1", doneOrPublishing)
	msgs := listOutboxMessages(t, c)
	if len(msgs) != 1 {
		t.Fatalf("outbox = %d", len(msgs))
	}
	pub := &recordingPRPublisher{}
	orr := &controller.OutboxMessageReconciler{Client: c, Scheme: scheme, Handlers: prHandlers(pub)}
	if _, err := orr.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: msgs[0].Name, Namespace: "default"}}); err != nil {
		t.Fatal(err)
	}
	body := pub.reqs[0].Body
	for _, want := range []string{"## Reviewer checklist", "- [ ] **U1/O2** — manager.yaml resource values",
		"AC1: The manager's resources are sized for the cache", "AI code review: met (config/manager/manager.yaml)",
		"D1 — Where are the values set?: manager.yaml"} {
		if !strings.Contains(body, want) {
			t.Fatalf("PR body misses %q:\n%s", want, body)
		}
	}
}

// AC-C15-5: the item detail exposes each run's and Unit's change summary — files, lines added and deleted, the paths —
// never the content.
func TestAC_C15_5_ChangeSummaryInTheItemDetail(t *testing.T) {
	run := agentRun("item-1-implement-u1-r1")
	run.Spec.WorkItemRef = factoryv1.LocalRef{Name: "item-1"}
	run.Spec.Stage, run.Spec.Unit = "implement", "U1"
	run.Status.Phase = factoryv1.RunSucceeded
	run.Status.Change = &factoryv1.ChangeSummary{Files: 3, Added: 24, Deleted: 8, Paths: []string{"a.go", "b.go", "c.yaml"}}
	c := testClient(t, testScheme(t), itemOf("item-1", "wf"), run, artifactOf("item-1", "u", "units-of-work", c15Units))
	base := uiServer(t, &ui.Handler{Client: c, Namespace: "default"})
	_, out := uiGet(t, base, "/api/v1/workitems/item-1")
	var d ui.ItemDetail
	_ = json.Unmarshal(out, &d)
	if len(d.Runs) != 1 || d.Runs[0].Change == nil || d.Runs[0].Change.Added != 24 {
		t.Fatalf("run change = %+v", d.Runs)
	}
	if len(d.Units.Units) != 1 || d.Units.Units[0].Change == nil || d.Units.Units[0].Change.Files != 3 ||
		len(d.Units.Units[0].Change.Paths) != 3 {
		t.Fatalf("unit change = %+v", d.Units)
	}
}
