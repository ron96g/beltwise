// Acceptance tests for C11 — Unit obligations are valid at planning, and some are verified by a human (ADR-0147).
// Registry: acceptance/criteria.yaml (ADR-0100).
package acceptance

import (
	"net/http"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/checks"
	"github.com/ron96g/beltwise/controlplane/internal/mcp"
	"github.com/ron96g/beltwise/controlplane/internal/planvalidate"
	"github.com/ron96g/beltwise/controlplane/internal/repository"
	runtimepkg "github.com/ron96g/beltwise/controlplane/internal/runtime"
	"github.com/ron96g/beltwise/controlplane/internal/tokens"
	"github.com/ron96g/beltwise/controlplane/internal/tools"
	"github.com/ron96g/beltwise/controlplane/internal/transcript"
)

// The item's repository declares these checks (as the live `controlplane` declares build, focused-tests, …).
var c11Repos = &repository.MemoryResolver{Repos: map[string]repository.Repository{
	"controlplane": {Name: "controlplane", Checks: map[string]repository.Check{"build": {Command: "make build"}, "focused-tests": {Command: "make test"}}},
}}

// planPublisher is the tool surface with the plan validators registered, as the composition root wires it.
func planPublisher(t *testing.T, outputs ...string) (*mcp.Server, tokens.Issuer, client.Client) {
	item := itemWithRepos("item-1", "plan", "controlplane")
	run := planRun("run-1", "plan")
	run.Spec.Outputs = outputs
	c := testClient(t, testScheme(t), artifactTypeResource(t, "units-of-work"), artifactTypeResource(t, "validation-plan"), item, run)
	issuer := tokens.NewIssuer()
	surface := tools.NewSurface(transcript.NewMemory())
	v := &planvalidate.Validator{Client: c, Repositories: c11Repos}
	surface.Register(tools.PublishArtifactDescriptor(), (&tools.ArtifactPublisher{Client: c, Types: artifactResolver(c), Namespace: "default",
		Validators: map[string]tools.ArtifactValidator{"units-of-work": v, "validation-plan": v}}).Tool())
	return &mcp.Server{Verifier: issuer, Surface: surface}, issuer, c
}

const undeclaredManifest = `{"units":[{"id":"U1","title":"Scope the cache","obligations":[
 {"id":"O1","description":"values reviewed","checks":["controlplane/manual-review","controlplane/build"]}]}]}`

const manualManifest = `{"units":[{"id":"U1","title":"Scope the cache","obligations":[
 {"id":"O1","description":"it builds","checks":["controlplane/build"]},
 {"id":"O2","description":"values reviewed","manual":{"reviewFocus":"manager.yaml values and docs","review":"MR1"}}]}]}`

// AC-C11-1: publish_artifact refuses a units-of-work manifest naming a check the item's repository does not declare,
// with the engine's own message and the declared checks per repository; nothing is recorded.
func TestAC_C11_1_UndeclaredCheckIsRefusedAtPublish(t *testing.T) {
	srv, issuer, c := planPublisher(t, "units-of-work")
	got, code := callTool(t, srv, issuer, "run-1", "publish_artifact", publishPlan("units-of-work", undeclaredManifest))
	if code != http.StatusOK || got["accepted"] != false {
		t.Fatalf("publish = %d %+v", code, got)
	}
	text := toJSON(got)
	for _, want := range []string{`declares no check \"manual-review\"`, `"controlplane/build"`, `"controlplane/focused-tests"`, "manual: {reviewFocus"} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing %q in %s", want, text)
		}
	}
	if n := len(listArtifacts(t, c)); n != 0 {
		t.Fatalf("recorded %d artifacts", n)
	}
}

// AC-C11-2: a manual obligation (`manual: {reviewFocus, review}`) is accepted; when the run's validation plan declares
// manual reviews, an obligation naming an unknown one is refused (the cross-reference), and the plan naming an
// undeclared check that is not one of its manual reviews is refused too.
func TestAC_C11_2_ManualObligationsAndTheValidationPlan(t *testing.T) {
	srv, issuer, _ := planPublisher(t, "units-of-work", "validation-plan")
	badPlan := `{"criteria":[{"id":"AC1","description":"d","checks":["controlplane/lint"],"manualReviews":["MR1"]}],` +
		`"checks":["controlplane/build","controlplane/lint"],"manualReview":[{"id":"MR1","focus":"values","criteria":["AC1"]}]}`
	got, _ := callTool(t, srv, issuer, "run-1", "publish_artifact", publishPlan("validation-plan", badPlan))
	if got["accepted"] != false || !strings.Contains(toJSON(got), `declares no check \"lint\"`) {
		t.Fatalf("validation plan with an undeclared check = %+v", got)
	}
	plan := `{"criteria":[{"id":"AC1","description":"d","checks":[],"manualReviews":["MR1"]}],` +
		`"checks":["controlplane/build"],"manualReview":[{"id":"MR1","focus":"values","criteria":["AC1"]}]}`
	if got, _ = callTool(t, srv, issuer, "run-1", "publish_artifact", publishPlan("validation-plan", plan)); got["accepted"] != true {
		t.Fatalf("validation plan = %+v", got)
	}
	wrong := strings.Replace(manualManifest, `"review":"MR1"`, `"review":"MR9"`, 1)
	if got, _ = callTool(t, srv, issuer, "run-1", "publish_artifact", publishPlan("units-of-work", wrong)); got["accepted"] != false ||
		!strings.Contains(toJSON(got), `manualReview \"MR9\"`) {
		t.Fatalf("unknown manual review = %+v", got)
	}
	if got, _ = callTool(t, srv, issuer, "run-1", "publish_artifact", publishPlan("units-of-work", manualManifest)); got["accepted"] != true {
		t.Fatalf("manual obligation = %+v", got)
	}
}

// AC-C11-3: a planning run (one that produces units-of-work or a validation plan) receives the item's declared
// readiness checks as a `readiness-checks` input.
func TestAC_C11_3_PlannerIsToldTheDeclaredChecks(t *testing.T) {
	bundle, _ := m4Bundle(t)
	rig := newM4Rig(t, &checks.FakeExecutor{}, artifactTypeResource(t, "units-of-work"),
		workflowOf("plan", stage("plan", func(s *factoryv1.StageSpec) {
			s.AgentRef = &factoryv1.LocalRef{Name: "planner"}
			s.Outputs = []string{"units-of-work"}
		})), itemWithRepos("item-1", "plan", "repo-a"))
	dp := unitsFake(bundle, nil)
	rig.ar.Provider = dp
	rig.ar.Repositories = &repository.MemoryResolver{Repos: map[string]repository.Repository{
		"repo-a": {Name: "repo-a", Checks: map[string]repository.Check{"unit-tests": {Command: "make test", Description: "the unit tests pass"}}}}}
	driveM4(t, rig, "item-1", false, func(*factoryv1.WorkItem) bool { return len(listAgentRuns(t, rig.c)) > 0 })
	driveM4(t, rig, "item-1", false, func(*factoryv1.WorkItem) bool { return true })
	run := listAgentRuns(t, rig.c)[0]
	spec, ok := dp.Spec("default", "item-1", run.Name)
	if !ok {
		t.Fatal("no run job")
	}
	for _, in := range spec.Inputs {
		if in.Type == "readiness-checks" && strings.Contains(in.Content, "`repo-a/unit-tests` — `make test` — the unit tests pass") &&
			strings.Contains(in.Content, "manual") {
			return
		}
	}
	t.Fatalf("no readiness-checks input: %+v", spec.Inputs)
}

const manualUnitsManifest = `{"units":[
 {"id":"u1","title":"First slice","dependsOn":[],"criteria":["AC-1"],"obligations":[
   {"id":"o1","description":"it works","checks":["repo-a/unit-tests"]},
   {"id":"o2","description":"docs reviewed","manual":{"reviewFocus":"the docs explain the namespace scope"}}]}
]}`

// AC-C11-4 / AC-C15-1: a Unit with a manual obligation is ready as soon as its readiness checks pass — no per-Unit
// Approval is created (ADR-0153 superseded ADR-0147 §4) — and a pending legacy per-Unit review is superseded so the
// item continues without a click.
func TestAC_C11_4_ManualObligationsDoNotStopTheUnit(t *testing.T) {
	bundle, _ := m4Bundle(t)
	legacy := &factoryv1.Approval{ObjectMeta: metav1.ObjectMeta{Name: "item-1-implement-u1-r1-review", Namespace: "default"},
		Spec: factoryv1.ApprovalSpec{WorkItemRef: factoryv1.LocalRef{Name: "item-1"}, Stage: "implement", Unit: "u1", Criteria: []string{"o2: docs"}}}
	rig := newM4Rig(t, &checks.FakeExecutor{}, artifactTypeResource(t, "unit-result"), unitsWorkflow("units"),
		itemWithRepos("item-1", "units", "repo-a"), unitsManifestArtifact("item-1", manualUnitsManifest), legacy)
	rig.ar.ArtifactTypes = artifactResolver(rig.c)
	rig.ar.Provider = unitsFake(bundle, map[string]runtimepkg.RunResult{"item-1-implement-u1-r1": unitRunResult("u1", "o1")})
	got := driveM4(t, rig, "item-1", true, atStage("review"))
	if got.Status.Stage != "review" {
		t.Fatalf("stage = %q (%s), want review: the Unit is ready on its checks", got.Status.Stage, got.Status.Message)
	}
	for _, a := range listApprovals(t, rig.c) {
		if a.Name != legacy.Name {
			t.Fatalf("an approval was created: %s", a.Name)
		}
		if !factoryv1.IsSuperseded(a.Labels) || a.Spec.Decision != "" {
			t.Fatalf("the legacy review = %+v, want superseded and undecided", a.ObjectMeta.Labels)
		}
	}
}
