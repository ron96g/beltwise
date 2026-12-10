package agent

import (
	"context"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
)

func resolverClient(t *testing.T, objs ...client.Object) *K8sResolver {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := factoryv1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	return &K8sResolver{
		Client:    fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).Build(),
		Namespace: "default",
	}
}

// AC-M16-1: Agent is a definition CRD; the resolver reads the Agent resource and projects its spec (role, model tier,
// skills, tools, human counterpart) and its body (prompt) to the port value.
func TestAC_M16_1_K8sResolverReadsAgentResources(t *testing.T) {
	planner := &factoryv1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "planner", Namespace: "default"},
		Spec: factoryv1.AgentSpec{
			Role:             "Planning Agent",
			Mode:             "all",
			Model:            &factoryv1.AgentModel{Tier: "reasoning"},
			SkillRefs:        []factoryv1.LocalRef{{Name: "unit-decomposition"}, {Name: "decision-sheet"}},
			Tools:            []string{"search_code", "read_file", "list_files"},
			HumanCounterpart: &factoryv1.AgentHumanCounterpart{Role: "product-owner"},
			Prompt:           "# Planner Agent\n\nYou produce a plan.",
		},
	}
	// An agent that declares no model tier and no human counterpart resolves with those fields empty.
	bare := &factoryv1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "bare", Namespace: "default"},
		Spec:       factoryv1.AgentSpec{Role: "Bare", Prompt: "body"},
	}
	resolver := resolverClient(t, planner, bare)
	ctx := context.Background()

	got, err := resolver.Resolve(ctx, "planner")
	if err != nil {
		t.Fatalf("resolve planner: %v", err)
	}
	if got.Name != "planner" || got.Role != "Planning Agent" || got.ModelTier != "reasoning" {
		t.Fatalf("resolved = %+v, want planner/reasoning", got)
	}
	if got.HumanCounterpart != "product-owner" {
		t.Fatalf("humanCounterpart = %q, want product-owner", got.HumanCounterpart)
	}
	// The mode (primary/subagent/all) is projected; it decides whether a run delivers the agent as a launchable
	// subagent (ADR-0118 §6).
	if got.Mode != "all" {
		t.Fatalf("mode = %q, want all", got.Mode)
	}
	if len(got.SkillRefs) != 2 || got.SkillRefs[0] != "unit-decomposition" || got.SkillRefs[1] != "decision-sheet" {
		t.Fatalf("skillRefs = %v", got.SkillRefs)
	}
	if len(got.Tools) != 3 || got.Tools[0] != "search_code" {
		t.Fatalf("tools = %v", got.Tools)
	}
	// The prompt is the Agent CR's body — the run's system prompt (ADR-0118 §2).
	if got.Prompt != "# Planner Agent\n\nYou produce a plan." {
		t.Fatalf("prompt = %q, want the CR body", got.Prompt)
	}

	plain, err := resolver.Resolve(ctx, "bare")
	if err != nil {
		t.Fatalf("resolve bare: %v", err)
	}
	if plain.ModelTier != "" || plain.HumanCounterpart != "" || len(plain.SkillRefs) != 0 {
		t.Fatalf("bare = %+v, want empty optional fields", plain)
	}
	if plain.Mode != "" {
		t.Fatalf("bare mode = %q, want empty (the CRD defaults it to primary)", plain.Mode)
	}

	// The Catalog capability lists every Agent (the run delivery resolves the launchable subagents from it).
	all, err := resolver.List(ctx)
	if err != nil {
		t.Fatalf("list agents: %v", err)
	}
	if len(all) != 2 || all[0].Name != "bare" || all[1].Name != "planner" {
		t.Fatalf("listed agents = %+v, want bare + planner (sorted)", all)
	}

	// An unknown agent is a clear error (a run that names it fails).
	if _, err := resolver.Resolve(ctx, "does-not-exist"); err == nil {
		t.Fatal("resolving an unknown agent should fail")
	}
}
