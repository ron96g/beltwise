// Acceptance tests for the `retrospective-review` gate type and the factory-retrospective workflow (M21, ADR-0041,
// ADR-0129 §2/§5): the gate is a registered human review (the Approval behaviour), and workflows/factory-retrospective.yaml
// applies as a v2 Workflow CR and flows analyze → proposal-review end to end — a `changes-requested` challenge loops the
// item back to analyze, bounded by maxAttempts — producing a real `improvement-proposal` and `improvement-review`.
// Registry: acceptance/criteria.yaml (ADR-0100).
package acceptance

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/api/meta"
	"sigs.k8s.io/yaml"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/agent"
	"github.com/ron96g/beltwise/controlplane/internal/controller"
	"github.com/ron96g/beltwise/controlplane/internal/gate"
	runtimepkg "github.com/ron96g/beltwise/controlplane/internal/runtime"
)

// improvementProposalMarkdown is the analyst's proposal (a read-only improvement, never implementation).
const improvementProposalMarkdown = "# Improvement proposal\n\n" +
	"Target: factory-plan's implement stage (revision 1). The code review found the /healthz change shipped with no test.\n" +
	"Proposed change: add a `check` gate that runs the repository's test command before code-review.\n"

// improvementReviewMarkdown is the reviewer's challenge of the proposal.
const improvementReviewMarkdown = "# Review\n\n" +
	"Approved: the proposal cites the missing test and proposes a measurable acceptance test. No unsafe assumptions.\n"

// retrospectiveWorkflowStages decodes workflows/factory-retrospective.yaml strictly and returns its stages in order and
// indexed by name, so both criteria assert against the real definition.
func retrospectiveWorkflowStages(t *testing.T, path string) ([]string, map[string]factoryv1.StageSpec) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var strict factoryv1.Workflow
	if err := yaml.UnmarshalStrict(data, &strict); err != nil {
		t.Fatalf("factory-retrospective.yaml does not decode strictly to the v2 Workflow schema: %v", err)
	}
	var order []string
	stages := map[string]factoryv1.StageSpec{}
	for _, phase := range strict.Spec.Phases {
		for _, st := range phase.Stages {
			order = append(order, st.Name)
			stages[st.Name] = st
		}
	}
	return order, stages
}

// AC-M21-8 (amended by ADR-0196): `retrospective-review` is a registered gate type with the Approval behaviour, and
// workflows/factory-retrospective.yaml applies as a v2 Workflow CR; its analyze stage proposes and challenges, the
// self-referential `improvement-review` input is recorded as missing on the first pass, a `changes-requested` challenge
// redoes the stage, and the item reaches the retrospective-review gate with a real report and review.
func TestAC_M21_8_FactoryRetrospectiveAppliesAndRunsEndToEnd(t *testing.T) {
	if b, ok := gate.Default().Behaviour("retrospective-review"); !ok || b != gate.Approval {
		t.Fatalf("retrospective-review behaviour = %q (registered=%v), want approval", b, ok)
	}
	path := filepath.Join(definitionsRoot, "workflows", "factory-retrospective.yaml")
	order, stages := retrospectiveWorkflowStages(t, path)
	if order[0] != "analyze" || order[1] != "implement" || order[2] != "ship" {
		t.Fatalf("stages = %v, want analyze, implement, ship, …", order)
	}
	an := stages["analyze"]
	if len(an.Steps) != 2 || an.Steps[0].AgentRef.Name != "retrospective-analyst" || an.Steps[1].AgentRef.Name != "retrospective-reviewer" {
		t.Fatalf("analyze steps = %+v, want propose by the analyst then challenge by the reviewer", an.Steps)
	}
	if an.Loop == nil || an.Loop.MaxAttempts != 2 || an.Loop.When == nil || an.Loop.When.Outcome != "changes-requested" {
		t.Fatalf("analyze loop = %+v, want maxAttempts 2 when changes-requested", an.Loop)
	}
	if g := an.Gate; g == nil || g.Type != "retrospective-review" || g.Routes["approve"].Next != "implement" {
		t.Fatalf("analyze gate = %+v, want retrospective-review approving to implement", an.Gate)
	}
	applyWorkflowStrict(t, definitionClient(t), path)

	workflow := workflowFromFile(t, filepath.Base(path))
	c := testClient(t, testScheme(t), workflow,
		itemOf("item-1", "factory-retrospective"),
		stepAgent("retrospective-analyst", "analyst system prompt", "reasoning"),
		stepAgent("retrospective-reviewer", "reviewer system prompt", "reasoning"),
		artifactTypeResource(t, "signal"),
		artifactTypeResource(t, "retrospective-report"),
		artifactTypeResource(t, "improvement-review"),
	)
	dp := runtimepkg.NewFake()
	dp.Done = true
	dp.Result = runtimepkg.RunResult{Status: runtimepkg.RunSucceeded, Outcome: "pass"}
	report := runtimepkg.Artifact{Type: "retrospective-report", Format: "json", Content: retroReport(nil)}
	dp.Results = map[string]runtimepkg.RunResult{
		"item-1-analyze-propose-r1": {Status: runtimepkg.RunSucceeded, Outcome: "pass", Artifacts: []runtimepkg.Artifact{report}},
		"item-1-analyze-challenge-r1": {Status: runtimepkg.RunSucceeded, Outcome: "changes-requested",
			Artifacts: []runtimepkg.Artifact{{Type: "improvement-review", Format: "markdown", Content: "# Review\n\nCite the run.\n"}}},
		"item-1-analyze-propose-r2": {Status: runtimepkg.RunSucceeded, Outcome: "pass", Artifacts: []runtimepkg.Artifact{report}},
		"item-1-analyze-challenge-r2": {Status: runtimepkg.RunSucceeded, Outcome: "approve",
			Artifacts: []runtimepkg.Artifact{{Type: "improvement-review", Format: "markdown", Content: improvementReviewMarkdown}}},
	}
	wi := &controller.WorkItemReconciler{Client: c, Scheme: testScheme(t)}
	ar := &controller.AgentRunReconciler{Client: c, Scheme: testScheme(t), Provider: dp,
		Agents: &agent.K8sResolver{Client: c, Namespace: "default"}, ArtifactTypes: artifactResolver(c)}
	got := drive(t, wi, ar, c, "item-1", reached(factoryv1.WorkItemPhase("AwaitingApproval")))
	if got.Status.Stage != "analyze" {
		t.Fatalf("stage = %q, want analyze (its gate): %q", got.Status.Stage, got.Status.Message)
	}
	if n := len(runsAtStage(t, c, "analyze")); n != 4 {
		t.Fatalf("analyze runs = %d, want 4 (the changes-requested challenge redid the stage)", n)
	}
	for _, typ := range []string{"retrospective-report", "improvement-review"} {
		if !hasArtifact(t, c, typ) {
			t.Fatalf("the item produced no %q artifact", typ)
		}
	}
	first := getRun(t, c, "item-1-analyze-propose-r1")
	if cond := meta.FindStatusCondition(first.Status.Conditions, "Inputs"); cond == nil ||
		cond.Reason != "MissingInputs" || !strings.Contains(cond.Message, "improvement-review") {
		t.Fatalf("first analyze run Inputs condition = %+v, want MissingInputs naming improvement-review", cond)
	}
}

// AC-M21-10: the retrospective workflow's agents declare OpenCode's native read-only tools (read/grep/glob) and the
// factory's `publish_artifact`, so the analyst can read the item's intent and the reviewer the proposal. The live run
// exposed the defect: the v1-authored agents declared `tools: []`, which denies every tool (ADR-0119 §3), so the analyst
// reported "inputs unreadable" and the reviewer requested changes on a proposal it could not see.
func TestAC_M21_10_RetrospectiveAgentsCanReadTheirInputs(t *testing.T) {
	for _, name := range []string{"retrospective-analyst", "retrospective-reviewer"} {
		a := agentFromMarkdown(t, name)
		declared := map[string]bool{}
		for _, tool := range a.Spec.Tools {
			declared[tool] = true
		}
		for _, want := range []string{"read", "grep", "glob", "publish_artifact"} {
			if !declared[want] {
				t.Fatalf("%s tools = %v, want %q declared (a tool an agent has not declared is denied, ADR-0119 §3)", name, a.Spec.Tools, want)
			}
		}
	}
}

// agentFromMarkdown loads an Agent definition from the repository's agents/<name>.md (frontmatter → spec), the source of
// truth to apply as a CR (AGENTS.md rule 22).
func agentFromMarkdown(t *testing.T, name string) factoryv1.Agent {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(definitionsRoot, "agents", name+".md"))
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.SplitN(string(data), "---", 3)
	if len(parts) < 3 {
		t.Fatalf("agents/%s.md has no YAML frontmatter", name)
	}
	var a factoryv1.Agent
	if err := yaml.Unmarshal([]byte(parts[1]), &a); err != nil {
		t.Fatalf("decode agents/%s.md frontmatter: %v", name, err)
	}
	return a
}

// AC-M21-9: the retrospective's loop is bounded — a challenge that always requests changes fails the item visibly at
// maxAttempts, never silently (ADR-0117 §4). The item loops back to analyze up to the bound and then fails with a
// message naming the loop limit.
// AC-C18-6: exhausting the outcome loop blocks the item (ADR-0156).
func TestAC_M21_9_ChangesRequestedLoopIsBounded(t *testing.T) {
	path := filepath.Join(definitionsRoot, "workflows", "factory-retrospective.yaml")
	workflow := workflowFromFile(t, filepath.Base(path))
	c := testClient(t, testScheme(t), workflow,
		itemOf("item-1", "factory-retrospective"),
		stepAgent("retrospective-analyst", "analyst system prompt", "reasoning"),
		stepAgent("retrospective-reviewer", "reviewer system prompt", "reasoning"),
		artifactTypeResource(t, "signal"),
		artifactTypeResource(t, "retrospective-report"),
		artifactTypeResource(t, "improvement-review"),
	)
	dp := runtimepkg.NewFake()
	dp.Done = true
	dp.Result = runtimepkg.RunResult{Status: runtimepkg.RunSucceeded, Outcome: "pass"}
	// The reviewer never stops requesting changes, so the loop can never resolve: the bound (maxAttempts 2) is hit on
	// the third challenge. Every run records its declared output.
	dp.Results = map[string]runtimepkg.RunResult{}
	report := runtimepkg.Artifact{Type: "retrospective-report", Format: "json", Content: retroReport(nil)}
	review := runtimepkg.Artifact{Type: "improvement-review", Format: "markdown", Content: "# Review\n\nChange this.\n"}
	for round := 1; round <= 3; round++ {
		dp.Results[fmt.Sprintf("item-1-analyze-propose-r%d", round)] = runtimepkg.RunResult{Status: runtimepkg.RunSucceeded, Outcome: "pass", Artifacts: []runtimepkg.Artifact{report}}
		dp.Results[fmt.Sprintf("item-1-analyze-challenge-r%d", round)] = runtimepkg.RunResult{Status: runtimepkg.RunSucceeded, Outcome: "changes-requested", Artifacts: []runtimepkg.Artifact{review}}
	}
	wi := &controller.WorkItemReconciler{Client: c, Scheme: testScheme(t)}
	ar := &controller.AgentRunReconciler{Client: c, Scheme: testScheme(t), Provider: dp,
		Agents: &agent.K8sResolver{Client: c, Namespace: "default"}, ArtifactTypes: artifactResolver(c)}

	got := drive(t, wi, ar, c, "item-1", reached(factoryv1.WorkItemPhase("Blocked")))
	if got.Status.Phase != factoryv1.WorkItemPhase("Blocked") {
		t.Fatalf("phase = %q, want Blocked (the loop used all its attempts, ADR-0156): message=%q", got.Status.Phase, got.Status.Message)
	}
	if !strings.Contains(got.Status.Message, "used all") {
		t.Fatalf("message = %q, want it to name the loop limit", got.Status.Message)
	}
	// The bound was reached, not exceeded silently: the challenge ran three times (one per visit), then failed.
	if n := len(runsAtStage(t, c, "analyze")); n != 6 {
		t.Fatalf("analyze runs = %d, want 6 — three visits of propose+challenge (the bound was reached, not exceeded silently)", n)
	}
}
