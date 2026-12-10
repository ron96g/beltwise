package skill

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

// AC-M16-1: Skill is a definition CRD; the resolver reads the Skill resource and projects its description and its body
// (instructions) to the port value.
func TestAC_M16_1_K8sResolverReadsSkillResources(t *testing.T) {
	planning := &factoryv1.Skill{
		ObjectMeta: metav1.ObjectMeta{Name: "implementation-planning", Namespace: "default"},
		Spec: factoryv1.SkillSpec{
			Description:  "Synthesize a research-backed implementation plan.",
			Instructions: "# Implementation planning\n\nResearch before asking.",
		},
	}
	resolver := resolverClient(t, planning)
	ctx := context.Background()

	got, err := resolver.Resolve(ctx, "implementation-planning")
	if err != nil {
		t.Fatalf("resolve skill: %v", err)
	}
	if got.Name != "implementation-planning" || got.Description != "Synthesize a research-backed implementation plan." {
		t.Fatalf("resolved = %+v", got)
	}
	// The instructions are the Skill CR's body — loaded just in time, never inlined (ADR-0118 §3).
	if got.Instructions != "# Implementation planning\n\nResearch before asking." {
		t.Fatalf("instructions = %q, want the CR body", got.Instructions)
	}

	if _, err := resolver.Resolve(ctx, "does-not-exist"); err == nil {
		t.Fatal("resolving an unknown skill should fail")
	}
}
