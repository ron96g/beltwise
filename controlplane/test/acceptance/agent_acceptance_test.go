// Acceptance tests for the Agent and Skill definition CRDs and for the run job delivering the agent, its skills and the
// stage's inputs (M16, ADR-0117 §1, ADR-0118 §8).
// Registry: acceptance/criteria.yaml (ADR-0100, AGENTS.md rule 22).
package acceptance

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/agent"
	runtimepkg "github.com/ron96g/beltwise/controlplane/internal/runtime"
	"github.com/ron96g/beltwise/controlplane/internal/skill"
)

const (
	plannerPrompt    = "# Planner Agent\n\nYou produce a complete, research-backed planning bundle for human review."
	planningSkill    = "Research before asking."
	planningSkillDoc = "Synthesize a readable research-backed implementation plan."
)

// markdownBody returns the Markdown body of an authored definition (the part after the YAML frontmatter).
func markdownBody(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.SplitN(string(data), "---", 3)
	if len(parts) != 3 {
		t.Fatalf("%s: missing YAML frontmatter", path)
	}
	return strings.TrimSpace(parts[2])
}

// AC-M16-1: Agent and Skill are fully-typed definition CRDs resolved from the API server; the authored agents/*.md and
// skills/*.md apply as CRs (frontmatter → spec, body → prompt/instructions), and an unknown spec field is rejected. The
// data plane materializes them as OpenCode config (.opencode/agents, .opencode/skills) — proven by the data-plane suite.
func TestAC_M16_1_AgentAndSkillDefinitionsApplyAsCRs(t *testing.T) {
	c := definitionClient(t)
	ctx := context.Background()

	// The authored Markdown is converted to CRs (the manifests repository's tools/definitions.py; the fixture's
	// generated/ is a snapshot of them, ADR-0195) and applied (rule 22).
	applyDefinitionFile(t, c, filepath.Join(definitionsRoot, "generated", "agents.yaml"))
	applyDefinitionFile(t, c, filepath.Join(definitionsRoot, "generated", "skills.yaml"))

	// (a) Every declared Agent field round-trips: a typed field is never pruned, and the body became the prompt.
	planner := getUnstructured(t, c, "Agent", "planner")
	if role, found, _ := unstructured.NestedString(planner.Object, "spec", "role"); !found || role != "Planning Agent" {
		t.Fatalf("spec.role pruned: %v", planner.Object["spec"])
	}
	if tier, found, _ := unstructured.NestedString(planner.Object, "spec", "model", "tier"); !found || tier != "reasoning" {
		t.Fatalf("spec.model.tier pruned: %v", planner.Object["spec"])
	}
	refs, found, _ := unstructured.NestedSlice(planner.Object, "spec", "skillRefs")
	if !found || len(refs) != 4 {
		t.Fatalf("spec.skillRefs pruned: %v", planner.Object["spec"])
	}
	if tools, found, _ := unstructured.NestedStringSlice(planner.Object, "spec", "tools"); !found || len(tools) != 4 {
		t.Fatalf("spec.tools pruned: %v", planner.Object["spec"])
	}
	if cp, found, _ := unstructured.NestedString(planner.Object, "spec", "humanCounterpart", "role"); !found || cp != "product-owner" {
		t.Fatalf("spec.humanCounterpart.role pruned: %v", planner.Object["spec"])
	}
	prompt, found, _ := unstructured.NestedString(planner.Object, "spec", "prompt")
	if !found || prompt != markdownBody(t, filepath.Join(definitionsRoot, "agents", "planner.md")) {
		t.Fatalf("spec.prompt is not the authored body: %q", prompt)
	}

	// (a) Every declared Skill field round-trips: the description and the body as instructions.
	planning := getUnstructured(t, c, "Skill", "implementation-planning")
	if desc, found, _ := unstructured.NestedString(planning.Object, "spec", "description"); !found || desc == "" {
		t.Fatalf("spec.description pruned: %v", planning.Object["spec"])
	}
	instructions, found, _ := unstructured.NestedString(planning.Object, "spec", "instructions")
	if !found || instructions != markdownBody(t, filepath.Join(definitionsRoot, "skills", "implementation-planning.md")) {
		t.Fatalf("spec.instructions is not the authored body: %q", instructions)
	}

	// (b) An unknown spec field is rejected: the schema is the contract (strong typing, no spec-level escape hatch).
	bogusAgent := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "factory.ai-dlc.io/v1alpha1",
		"kind":       "Agent",
		"metadata":   map[string]any{"name": "bogus-agent", "namespace": "default"},
		"spec":       map[string]any{"role": "x", "prompt": "y", "bogus": true},
	}}
	if err := c.Create(ctx, bogusAgent, client.FieldValidation(metav1.FieldValidationStrict)); err == nil {
		t.Fatal("an Agent with an unknown spec field should be rejected (strong typing)")
	}
	bogusSkill := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "factory.ai-dlc.io/v1alpha1",
		"kind":       "Skill",
		"metadata":   map[string]any{"name": "bogus-skill", "namespace": "default"},
		"spec":       map[string]any{"description": "x", "instructions": "y", "bogus": true},
	}}
	if err := c.Create(ctx, bogusSkill, client.FieldValidation(metav1.FieldValidationStrict)); err == nil {
		t.Fatal("a Skill with an unknown spec field should be rejected (strong typing)")
	}

	// A named Agent and Skill still resolve from the applied CRs through the Kubernetes-backed resolvers (no filesystem
	// read at runtime).
	resolvedAgent, err := (&agent.K8sResolver{Client: c, Namespace: "default"}).Resolve(ctx, "planner")
	if err != nil {
		t.Fatalf("resolve agent: %v", err)
	}
	if resolvedAgent.ModelTier != "reasoning" || resolvedAgent.HumanCounterpart != "product-owner" || len(resolvedAgent.SkillRefs) != 4 {
		t.Fatalf("resolved agent = %+v", resolvedAgent)
	}
	if !strings.Contains(resolvedAgent.Prompt, "planning bundle") {
		t.Fatalf("resolved agent prompt is not the authored body: %q", resolvedAgent.Prompt)
	}
	resolvedSkill, err := (&skill.K8sResolver{Client: c, Namespace: "default"}).Resolve(ctx, "implementation-planning")
	if err != nil {
		t.Fatalf("resolve skill: %v", err)
	}
	if resolvedSkill.Description == "" || !strings.Contains(resolvedSkill.Instructions, "Research before asking") {
		t.Fatalf("resolved skill = %+v", resolvedSkill)
	}
}

// AC-M16-2: at an agent stage the run selects the OpenCode agent named by the stage's agentRef — its system prompt is the
// resolved Agent CR's body, its model is delivered as `tier:<tier>` for the proxy, and the factory sets its mode, steps
// and tools; the task is a real instruction, never the runner's placeholder.
func TestAC_M16_2_AgentStageDeliversTheResolvedAgent(t *testing.T) {
	scheme := testScheme(t)
	workflow := workflowOf("agent-run",
		stage("plan", func(s *factoryv1.StageSpec) {
			s.AgentRef = &factoryv1.LocalRef{Name: "planner"}
			s.Outputs = []string{"implementation-plan"}
		}),
		stage("plan-approval", func(s *factoryv1.StageSpec) { s.Gate = &factoryv1.GateSpec{Type: "human-approval"} }),
	)
	planner := &factoryv1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "planner", Namespace: "default"},
		Spec: factoryv1.AgentSpec{
			Role:      "Planning Agent",
			Model:     &factoryv1.AgentModel{Tier: "reasoning"},
			SkillRefs: []factoryv1.LocalRef{{Name: "implementation-planning"}},
			Tools:     []string{"publish_artifact", "read", "grep"},
			Prompt:    plannerPrompt,
		},
	}
	planning := &factoryv1.Skill{
		ObjectMeta: metav1.ObjectMeta{Name: "implementation-planning", Namespace: "default"},
		Spec:       factoryv1.SkillSpec{Description: planningSkillDoc, Instructions: planningSkill},
	}
	c := testClient(t, scheme, workflow, planner, planning, artifactTypeResource(t, "implementation-plan"), itemOf("item-1", "agent-run"))

	dp := runtimepkg.NewFake()
	dp.Done = true
	dp.Result = runtimepkg.RunResult{Status: runtimepkg.RunSucceeded,
		Artifacts: []runtimepkg.Artifact{{Type: "implementation-plan", Format: "json", Content: planImplementationPlan}}}
	wi, ar := reconcilers(scheme, c, dp)
	ar.ArtifactTypes = artifactResolver(c)
	ar.Agents = &agent.K8sResolver{Client: c, Namespace: "default"}
	ar.Skills = &skill.K8sResolver{Client: c, Namespace: "default"}

	drive(t, wi, ar, c, "item-1", atStage("plan-approval"))

	spec, ok := dp.Spec("default", "item-1", "item-1-plan-r1")
	if !ok {
		t.Fatal("the planner run was not started")
	}
	// The agent is the resolved Agent CR: its id, its body as the system prompt, the factory's mode/steps and its tools.
	if spec.Agent.ID != "planner" {
		t.Fatalf("agent id = %q, want planner", spec.Agent.ID)
	}
	if spec.Agent.System != plannerPrompt {
		t.Fatalf("agent system = %q, want the Agent CR's body", spec.Agent.System)
	}
	if spec.Agent.Mode != "primary" || spec.Agent.Steps != 80 {
		t.Fatalf("agent mode/steps = %q/%d, want primary/80 (the factory default budget)", spec.Agent.Mode, spec.Agent.Steps)
	}
	if len(spec.Agent.Tools) != 3 || spec.Agent.Tools[0] != "publish_artifact" {
		t.Fatalf("agent tools = %v, want the agent's declared tools", spec.Agent.Tools)
	}
	// The model is the agent's tier as `tier:<tier>` (the proxy resolves it, rule 17) — never a bare tier.
	if spec.Model.Name != "tier:reasoning" {
		t.Fatalf("model = %q, want tier:reasoning", spec.Model.Name)
	}
	// The agent's skills are delivered (the body is not inlined; it loads just in time — AC-M16-3).
	if len(spec.Skills) != 1 || spec.Skills[0].ID != "implementation-planning" || spec.Skills[0].Instructions != planningSkill {
		t.Fatalf("skills = %+v, want the agent's skill delivered", spec.Skills)
	}
	// The task is a real instruction, never the runner's placeholder ("do the task").
	if spec.Task.User == "" || spec.Task.User == "do the task" {
		t.Fatalf("task = %q, want a real stage instruction", spec.Task.User)
	}
	if !strings.Contains(spec.Task.User, "plan") {
		t.Fatalf("task = %q, want it to name the stage", spec.Task.User)
	}
}

// AC-M16-7: the run job carries the subagents the run's agent may launch (ADR-0118 §6). A `subagent`/`all` Agent
// definition in the namespace is delivered (except the selected agent), materialized with mode subagent, and the
// subagents' skills are unioned into the run's delivered skills.
func TestAC_M16_7_RunJobDeliversLaunchableSubagents(t *testing.T) {
	scheme := testScheme(t)
	workflow := workflowOf("subagents",
		stage("plan", func(s *factoryv1.StageSpec) { s.AgentRef = &factoryv1.LocalRef{Name: "planner"} }),
	)
	planner := &factoryv1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "planner", Namespace: "default"},
		Spec: factoryv1.AgentSpec{
			Role:      "Planning Agent",
			SkillRefs: []factoryv1.LocalRef{{Name: "planning"}},
			Tools:     []string{"read"},
			Prompt:    plannerPrompt,
		},
	}
	researcher := &factoryv1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "code-researcher", Namespace: "default"},
		Spec: factoryv1.AgentSpec{
			Role:      "Codebase Researcher",
			Mode:      "subagent",
			SkillRefs: []factoryv1.LocalRef{{Name: "research"}},
			Tools:     []string{"read", "grep"},
			Prompt:    "researcher body",
		},
	}
	reviewer := &factoryv1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "reviewer", Namespace: "default"},
		Spec: factoryv1.AgentSpec{
			Role:      "Reviewer",
			Mode:      "all",
			SkillRefs: []factoryv1.LocalRef{{Name: "code-review"}},
			Tools:     []string{"read"},
			Prompt:    "reviewer body",
		},
	}
	c := testClient(t, scheme,
		workflow, planner, researcher, reviewer, itemOf("item-1", "subagents"),
		&factoryv1.Skill{ObjectMeta: metav1.ObjectMeta{Name: "planning", Namespace: "default"}, Spec: factoryv1.SkillSpec{Description: "plan", Instructions: "plan body"}},
		&factoryv1.Skill{ObjectMeta: metav1.ObjectMeta{Name: "research", Namespace: "default"}, Spec: factoryv1.SkillSpec{Description: "research", Instructions: "research body"}},
		&factoryv1.Skill{ObjectMeta: metav1.ObjectMeta{Name: "code-review", Namespace: "default"}, Spec: factoryv1.SkillSpec{Description: "review", Instructions: "review body"}},
	)

	dp := runtimepkg.NewFake()
	dp.Done = true
	dp.Result = runtimepkg.RunResult{Status: runtimepkg.RunSucceeded}
	wi, ar := reconcilers(scheme, c, dp)
	ar.Agents = &agent.K8sResolver{Client: c, Namespace: "default"}
	ar.Skills = &skill.K8sResolver{Client: c, Namespace: "default"}

	drive(t, wi, ar, c, "item-1", reached(factoryv1.WorkItemPhase("Done")))

	spec, ok := dp.Spec("default", "item-1", "item-1-plan-r1")
	if !ok {
		t.Fatal("the planner run was not started")
	}
	// The selected agent is primary (it declares no mode; the CRD defaults it).
	if spec.Agent.ID != "planner" || spec.Agent.Mode != "primary" {
		t.Fatalf("agent = %+v, want planner/primary", spec.Agent)
	}
	// The subagent-capable agents are delivered as launchable subagents, each materialized with mode subagent.
	got := map[string]string{}
	for _, s := range spec.Subagents {
		got[s.ID] = s.Mode
		if s.System == "" {
			t.Fatalf("subagent %q has no system prompt", s.ID)
		}
	}
	if len(spec.Subagents) != 2 || got["code-researcher"] != "subagent" || got["reviewer"] != "subagent" {
		t.Fatalf("subagents = %+v, want code-researcher + reviewer with mode subagent", spec.Subagents)
	}
	// The primary's and the subagents' skills are unioned into the run's delivered skills.
	ids := map[string]bool{}
	for _, s := range spec.Skills {
		ids[s.ID] = true
	}
	if !ids["planning"] || !ids["research"] || !ids["code-review"] {
		t.Fatalf("skills = %+v, want the primary's and the subagents' skills", spec.Skills)
	}
}

// AC-M16-4: the stage's declared inputs are delivered as readable files with a short index, not inlined. The control
// plane delivers the artifacts in the run job; the **data plane** owns the index (it writes the files and their
// content-derived extension), so the prompt carries the task, never a control-plane index or the content (ADR-0118
// §4/§8). The index the model actually sees is proven by the data-plane suite (AC-M16-5).
func TestAC_M16_4_StageInputsAreDeliveredAsFilesWithAnIndex(t *testing.T) {
	scheme := testScheme(t)
	workflow := workflowOf("inputs",
		stage("plan", func(s *factoryv1.StageSpec) {
			s.AgentRef = &factoryv1.LocalRef{Name: "planner"}
			s.Inputs = []string{"spec"}
		}),
	)
	planner := &factoryv1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "planner", Namespace: "default"},
		Spec:       factoryv1.AgentSpec{Role: "Planning Agent", Prompt: plannerPrompt},
	}
	// The item's upstream artifact: the spec a triage stage produced (ADR-0118 §4).
	specArtifact := &factoryv1.Artifact{
		ObjectMeta: metav1.ObjectMeta{Name: "item-1-spec", Namespace: "default"},
		Spec: factoryv1.ArtifactSpec{
			WorkItemRef:     factoryv1.LocalRef{Name: "item-1"},
			Stage:           "triage",
			ArtifactTypeRef: factoryv1.LocalRef{Name: "spec"},
			Content:         "the approved specification body",
		},
	}
	c := testClient(t, scheme, artifactTypeResource(t, "spec"), workflow, planner, specArtifact, itemOf("item-1", "inputs"))

	dp := runtimepkg.NewFake()
	dp.Done = true
	dp.Result = runtimepkg.RunResult{Status: runtimepkg.RunSucceeded}
	wi, ar := reconcilers(scheme, c, dp)
	ar.Agents = &agent.K8sResolver{Client: c, Namespace: "default"}
	ar.ArtifactTypes = artifactResolver(c)

	drive(t, wi, ar, c, "item-1", reached(factoryv1.WorkItemPhase("Done")))

	spec, ok := dp.Spec("default", "item-1", "item-1-plan-r1")
	if !ok {
		t.Fatal("the planner run was not started")
	}
	// The input is delivered as a readable artifact, with the ArtifactType's one-line description.
	if len(spec.Inputs) != 1 {
		t.Fatalf("inputs = %+v, want the stage's one input", spec.Inputs)
	}
	in := spec.Inputs[0]
	if in.Type != "spec" || in.Content != "the approved specification body" {
		t.Fatalf("input = %+v, want the spec artifact", in)
	}
	if in.Description != "Intent, user stories with acceptance criteria, NFRs, and risks." {
		t.Fatalf("input description = %q, want the ArtifactType's description", in.Description)
	}
	// The control plane delivers the input as a file in the run job and leaves the index to the data plane (ADR-0118
	// §4/§8): the prompt carries the task, never a control-plane-built index or the input's content.
	if strings.Contains(spec.Task.User, ".factory/inputs/") {
		t.Fatalf("task = %q, the control plane built an input index; the data plane owns it (ADR-0118 §4/§8)", spec.Task.User)
	}
	if strings.Contains(spec.Task.User, "the approved specification body") {
		t.Fatalf("task = %q, the input content was inlined into the prompt", spec.Task.User)
	}
}
