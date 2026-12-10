// Acceptance tests for C30 — the candidate only moves forward; a review loop redoes the Units it names (ADR-0179).
// The real item engine and workspace controller over one fake client; a scripted data plane stands in for the run and
// check controllers so every export is a distinct commit whose parent is the commit the run started from — the commit
// graph the monotonicity assertions walk. Registry: acceptance/criteria.yaml.
package acceptance

import (
	"context"
	"fmt"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/checks"
	"github.com/ron96g/beltwise/controlplane/internal/mcp"
	"github.com/ron96g/beltwise/controlplane/internal/planvalidate"
	"github.com/ron96g/beltwise/controlplane/internal/tokens"
	"github.com/ron96g/beltwise/controlplane/internal/tools"
	"github.com/ron96g/beltwise/controlplane/internal/transcript"
)

// c30Manifest is the incident's shape: u1 → u2 → u3, where u3 (the docs) has no readiness check.
const c30Manifest = `{"units":[
 {"id":"u1","title":"Scope the API","dependsOn":[],"criteria":["AC-1"],"obligations":[{"id":"o1","description":"it works","checks":["repo-a/unit-tests"]}]},
 {"id":"u2","title":"Harden the handler","dependsOn":["u1"],"criteria":["AC-2"],"obligations":[{"id":"o2","description":"it still works","checks":["repo-a/unit-tests"]}]},
 {"id":"u3","title":"Document it","dependsOn":["u2"],"criteria":["AC-3"],"obligations":[{"id":"o3","description":"the docs explain it","manual":{"reviewFocus":"docs"}}]}
]}`

// c30Sim is the scripted data plane and check executor: every implementing run exports a fresh commit whose parent is
// the commit it started from (the item's candidate at start, else the pinned base); the n-th review publishes the n-th
// scripted report.
type c30Sim struct {
	t       *testing.T
	rig     *m4Rig
	parent  map[string]string
	n       int
	reviews []string
	// history is every value status.candidateCommit took, in order.
	history []string
}

func newC30(t *testing.T, reviews ...string) *c30Sim {
	t.Helper()
	wf := workflowOf("c30",
		stage("implement", func(s *factoryv1.StageSpec) {
			s.AgentRef = &factoryv1.LocalRef{Name: "developer"}
			s.Outputs = []string{"unit-result"}
			s.Loop = &factoryv1.StageLoopSpec{When: &factoryv1.LoopWhenSpec{Check: "failed"}, MaxAttempts: 2}
		}),
		stage("code-review", func(s *factoryv1.StageSpec) {
			s.AgentRef = &factoryv1.LocalRef{Name: "reviewer"}
			s.Inputs = []string{"units-of-work"}
			s.Outputs = []string{"code-review-report"}
			s.Loop = &factoryv1.StageLoopSpec{When: &factoryv1.LoopWhenSpec{Outcome: "changes-requested"}, Goto: "implement", MaxAttempts: 2}
		}),
	)
	wf.Spec.UnitExecution = &factoryv1.UnitExecutionSpec{Stage: "implement"}
	rig := newM4Rig(t, &checks.FakeExecutor{}, wf, itemWithRepos("item-1", "c30", "repo-a"), unitsManifestArtifact("item-1", c30Manifest))
	return &c30Sim{t: t, rig: rig, parent: map[string]string{}, reviews: reviews}
}

// step runs one reconcile of the engine and the workspaces, then finishes every pending run and check.
func (s *c30Sim) step() {
	t, ctx := s.t, context.Background()
	key := types.NamespacedName{Name: "item-1", Namespace: "default"}
	if _, err := s.rig.wi.Reconcile(ctx, ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatalf("workitem reconcile: %v", err)
	}
	for _, ws := range listWorkspaces(t, s.rig.c) {
		if _, err := s.rig.ws.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Name: ws.Name, Namespace: "default"}}); err != nil {
			t.Fatal(err)
		}
	}
	s.observe()
	for _, run := range listAgentRuns(t, s.rig.c) {
		if run.Status.Phase != "" {
			continue
		}
		s.finish(&run)
	}
	for _, cr := range listCheckRuns(t, s.rig.c) {
		if cr.Status.Phase != "" {
			continue
		}
		cr.Status.Phase = factoryv1.CheckRunSucceeded
		cr.Status.Result = factoryv1.CheckPass
		if err := s.rig.c.Status().Update(ctx, &cr); err != nil {
			t.Fatal(err)
		}
	}
	s.observe()
}

func (s *c30Sim) observe() {
	c := getItem(s.t, s.rig.c, "item-1").Status.CandidateCommit
	if c != "" && (len(s.history) == 0 || s.history[len(s.history)-1] != c) {
		s.history = append(s.history, c)
	}
}

// finish plays the data plane for one run: it starts from the item's current candidate (as the run controller resolves
// it at start, ADR-0127) and ends with its export and declared output.
func (s *c30Sim) finish(run *factoryv1.AgentRun) {
	t, ctx := s.t, context.Background()
	item := getItem(t, s.rig.c, "item-1")
	base := item.Status.CandidateCommit
	if base == "" {
		base = "base"
	}
	run.Status.Phase = factoryv1.RunSucceeded
	run.Status.BaseCommit = base
	var typ, content string
	if run.Spec.Unit != "" {
		s.n++
		export := fmt.Sprintf("c%02d-%s", s.n, run.Spec.Unit)
		s.parent[export] = base
		run.Status.ExportRef = export
		run.Status.Result = &factoryv1.AgentRunResult{Outcome: "complete"}
		typ, content = "unit-result", unitResult(run.Spec.Unit, "o"+run.Spec.Unit[1:])
	} else {
		report := s.reviews[0]
		if len(s.reviews) > 1 {
			s.reviews = s.reviews[1:]
		}
		verdict := "approve"
		if strings.Contains(report, `"changes-requested"`) {
			verdict = "changes-requested"
		}
		run.Status.Result = &factoryv1.AgentRunResult{Outcome: verdict}
		typ, content = "code-review-report", report
	}
	if err := s.rig.c.Status().Update(ctx, run); err != nil {
		t.Fatal(err)
	}
	a := &factoryv1.Artifact{
		ObjectMeta: metav1.ObjectMeta{Name: run.Name + "-" + typ, Namespace: "default"},
		Spec: factoryv1.ArtifactSpec{WorkItemRef: factoryv1.LocalRef{Name: "item-1", Namespace: "default"}, Stage: run.Spec.Stage,
			ArtifactTypeRef: factoryv1.LocalRef{Name: typ}, Content: content, ProducedBy: &factoryv1.LocalRef{Name: run.Name, Namespace: "default"}},
	}
	if err := s.rig.c.Create(ctx, a); err != nil {
		t.Fatal(err)
	}
}

func (s *c30Sim) until(stop func(*factoryv1.WorkItem) bool) *factoryv1.WorkItem {
	for i := 0; i < 60; i++ {
		s.step()
		if got := getItem(s.t, s.rig.c, "item-1"); stop(got) {
			return got
		}
	}
	s.t.Fatalf("the item did not converge: %+v", getItem(s.t, s.rig.c, "item-1").Status)
	return nil
}

// descends reports whether commit has ancestor in its first-parent chain.
func (s *c30Sim) descends(commit, ancestor string) bool {
	for c := commit; c != ""; c = s.parent[c] {
		if c == ancestor {
			return true
		}
	}
	return false
}

// unitRunsByRound maps each Unit to the rounds it ran in.
func (s *c30Sim) unitRunsByRound() map[string][]string {
	out := map[string][]string{}
	for _, r := range listAgentRuns(s.t, s.rig.c) {
		if r.Spec.Unit != "" {
			out[r.Spec.Unit] = append(out[r.Spec.Unit], r.Labels[factoryv1.RunRoundLabel])
		}
	}
	return out
}

func c30Review(verdict string, findings string) string {
	return `{"verdict":"` + verdict + `","summary":"The candidate implements most of the approved plan.","findings":[` + findings + `]}`
}

var approved = c30Review("approve", "")

// AC-C30-1: a run's export becomes the item's candidate only when the run started from the current candidate; the
// export of a run that started from an older commit (a stale run) never resets the candidate.
func TestAC_C30_1_AStaleExportNeverResetsTheCandidate(t *testing.T) {
	s := newC30(t, approved)
	s.until(func(wi *factoryv1.WorkItem) bool { return wi.Status.Stage == "code-review" })
	item := getItem(t, s.rig.c, "item-1")
	head := item.Status.CandidateCommit
	// u3's attempt is the stage's newest run: make it look like it started from an older commit and exported a
	// sibling of the head, then put the item back at the Unit stage with u3 not yet ready in its round.
	var u3 factoryv1.AgentRun
	for _, r := range listAgentRuns(t, s.rig.c) {
		if r.Spec.Unit == "u3" {
			u3 = r
		}
	}
	u3.Status.BaseCommit = s.parent[s.parent[head]]
	u3.Status.ExportRef = "stale-export"
	if err := s.rig.c.Status().Update(context.Background(), &u3); err != nil {
		t.Fatal(err)
	}
	for _, a := range listArtifacts(t, s.rig.c) {
		if a.Spec.ProducedBy != nil && a.Spec.ProducedBy.Name == u3.Name {
			if err := s.rig.c.Delete(context.Background(), &a); err != nil {
				t.Fatal(err)
			}
		}
	}
	item.Status.Stage = "implement"
	item.Status.Round = 1
	if err := s.rig.c.Status().Update(context.Background(), item); err != nil {
		t.Fatal(err)
	}
	if _, err := s.rig.wi.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "item-1", Namespace: "default"}}); err != nil {
		t.Fatal(err)
	}
	if got := getItem(t, s.rig.c, "item-1").Status.CandidateCommit; got != head {
		t.Fatalf("candidate = %s, want %s (a stale export must not be folded)", got, head)
	}
}

// AC-C30-2: the incident — u1, u2, u3 ready, the code review requests changes on u3's docs, the loop re-enters the Unit
// stage — never drops u3's commit: every new candidate descends from the previous one (monotonic), the redone u3 starts
// from the candidate holding its earlier commit, and the final candidate holds every Unit's work.
func TestAC_C30_2_ReviewLoopNeverDropsALaterUnitsCommit(t *testing.T) {
	s := newC30(t,
		c30Review("changes-requested", `{"severity":"blocking","path":"docs/api.md","message":"the docs miss the scope","units":["u3"]}`),
		approved)
	got := s.until(func(wi *factoryv1.WorkItem) bool { return wi.Status.Phase == "Done" || wi.Status.Phase == "Blocked" })
	if got.Status.Phase != "Done" {
		t.Fatalf("item = %s %q", got.Status.Phase, got.Status.Message)
	}
	for i := 1; i < len(s.history); i++ {
		if !s.descends(s.history[i], s.history[i-1]) {
			t.Fatalf("candidate moved backwards: %s does not descend from %s (history %v)", s.history[i], s.history[i-1], s.history)
		}
	}
	var firstU3 string
	for c := range s.parent {
		if strings.HasSuffix(c, "-u3") && (firstU3 == "" || c < firstU3) {
			firstU3 = c
		}
	}
	if !s.descends(got.Status.CandidateCommit, firstU3) {
		var runs []string
		for _, r := range listAgentRuns(t, s.rig.c) {
			runs = append(runs, fmt.Sprintf("%s base=%s export=%s", r.Name, r.Status.BaseCommit, r.Status.ExportRef))
		}
		t.Fatalf("final candidate %s lost u3's first commit %s; history %v; runs %v", got.Status.CandidateCommit, firstU3, s.history, runs)
	}
	for _, r := range listAgentRuns(t, s.rig.c) {
		if r.Spec.Unit == "u3" && r.Labels[factoryv1.RunRoundLabel] != "1" && !s.descends(r.Status.BaseCommit, firstU3) {
			t.Fatalf("redone u3 started from %s, not from the candidate holding %s", r.Status.BaseCommit, firstU3)
		}
	}
}

// AC-C30-4: a changes-requested loop into the Unit stage redoes exactly the Units its blocking findings name plus their
// downstream Units, each from the current candidate with the triggering report as an input; every other Unit keeps its
// ready state (including its readiness checks), and a Unit without readiness checks is redone when named.
func TestAC_C30_4_ReviewLoopRedoesTheNamedUnitsAndTheirDownstream(t *testing.T) {
	s := newC30(t,
		c30Review("changes-requested", `{"severity":"blocking","path":"api/handler.go","message":"the handler leaks the path","units":["u2"]},`+
			`{"severity":"non-blocking","path":"api/scope.go","message":"a nicer name","units":["u1"]}`),
		approved)
	got := s.until(func(wi *factoryv1.WorkItem) bool { return wi.Status.Phase == "Done" || wi.Status.Phase == "Blocked" })
	if got.Status.Phase != "Done" {
		t.Fatalf("item = %s %q", got.Status.Phase, got.Status.Message)
	}
	rounds := s.unitRunsByRound()
	if len(rounds["u1"]) != 1 || len(rounds["u2"]) != 2 || len(rounds["u3"]) != 2 {
		t.Fatalf("unit runs by round = %v, want u1 once, u2 and u3 (downstream, no checks) twice", rounds)
	}
	for _, r := range listAgentRuns(t, s.rig.c) {
		if r.Spec.Unit == "" || r.Labels[factoryv1.RunRoundLabel] == "1" {
			continue
		}
		if !contains(r.Spec.Inputs, "code-review-report") || !strings.Contains(r.Spec.Task, "review requested changes") {
			t.Fatalf("redo run %s inputs %v task %q", r.Name, r.Spec.Inputs, r.Spec.Task)
		}
	}
}

// AC-C30-5: a blocking finding that names no Unit redoes every Unit, in manifest order.
func TestAC_C30_5_AnUnattributedBlockingFindingRedoesEveryUnit(t *testing.T) {
	s := newC30(t,
		c30Review("changes-requested", `{"severity":"blocking","path":"api/handler.go","message":"the change misses the plan"}`),
		approved)
	got := s.until(func(wi *factoryv1.WorkItem) bool { return wi.Status.Phase == "Done" || wi.Status.Phase == "Blocked" })
	if got.Status.Phase != "Done" {
		t.Fatalf("item = %s %q", got.Status.Phase, got.Status.Message)
	}
	rounds := s.unitRunsByRound()
	for _, u := range []string{"u1", "u2", "u3"} {
		if len(rounds[u]) != 2 {
			t.Fatalf("unit runs by round = %v, want every Unit twice", rounds)
		}
	}
	// Manifest order: in the redo round each Unit starts from the previous Unit's export.
	var redo []factoryv1.AgentRun
	for _, r := range listAgentRuns(t, s.rig.c) {
		if r.Spec.Unit != "" && r.Labels[factoryv1.RunRoundLabel] != "1" {
			redo = append(redo, r)
		}
	}
	byUnit := map[string]factoryv1.AgentRun{}
	for _, r := range redo {
		byUnit[r.Spec.Unit] = r
	}
	if byUnit["u2"].Status.BaseCommit != byUnit["u1"].Status.ExportRef || byUnit["u3"].Status.BaseCommit != byUnit["u2"].Status.ExportRef {
		t.Fatalf("redo order broken: %+v", byUnit)
	}
}

// AC-C30-3: code-review-report findings may name the Units they concern (`units`); publish refuses a Unit id the item's
// units-of-work manifest does not declare with a repair error, and accepts the manifest's ids.
func TestAC_C30_3_FindingUnitsAreValidatedAtPublish(t *testing.T) {
	run := planRun("run-1", "code-review")
	run.Spec.Outputs = []string{"code-review-report"}
	c := testClient(t, testScheme(t), artifactTypeResource(t, "code-review-report"), planItem("item-1"), run,
		artifactOf("item-1", "u", "units-of-work", c30Manifest))
	issuer := tokens.NewIssuer()
	surface := tools.NewSurface(transcript.NewMemory())
	v := &planvalidate.Validator{Client: c}
	surface.Register(tools.PublishArtifactDescriptor(), (&tools.ArtifactPublisher{Client: c, Types: artifactResolver(c), Namespace: "default",
		Validators: map[string]tools.ArtifactValidator{planvalidate.CodeReviewReport: v}}).Tool())
	srv := &mcp.Server{Verifier: issuer, Surface: surface}
	bad := c30Review("changes-requested", `{"severity":"blocking","path":"docs/api.md","message":"the docs are missing","units":["u9"]}`)
	got, _ := callTool(t, srv, issuer, "run-1", "publish_artifact", publishPlan("code-review-report", bad))
	if got["accepted"] != false || !strings.Contains(toJSON(got), `\"u9\" is not a Unit`) || !strings.Contains(toJSON(got), "u1, u2, u3") {
		t.Fatalf("unknown unit = %s", toJSON(got))
	}
	ok := strings.TrimSuffix(c30Review("changes-requested", `{"severity":"blocking","path":"docs/api.md","message":"the docs are missing","units":["u3"]}`), "}") +
		`,"obligations":[{"unit":"u3","obligation":"o3","verdict":"not-met","evidence":["docs/api.md"]}]}`
	if got, _ = callTool(t, srv, issuer, "run-1", "publish_artifact", publishPlan("code-review-report", ok)); got["accepted"] != true {
		t.Fatalf("known unit = %s", toJSON(got))
	}
}
