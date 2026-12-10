package modelprovider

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

// AC-C2-1: ModelProvider is a definition CRD; the resolver reads the ModelProvider resource from the API server (never
// the filesystem), projecting its tier→model mapping, its agent overrides and its secretRef name; a missing name is a
// clear error. It also lists every provider, sorted (the proxy's selection must be deterministic).
func TestAC_C2_1_K8sResolverReadsModelProviderResources(t *testing.T) {
	openrouter := &factoryv1.ModelProvider{
		ObjectMeta: metav1.ObjectMeta{Name: "openrouter", Namespace: "default"},
		Spec: factoryv1.ModelProviderSpec{
			Type:        "openai-compatible",
			BaseURL:     "https://openrouter.ai/api/v1",
			SecretRef:   &factoryv1.SecretKeySelector{Name: "openrouter-api-key", Key: "api-key"},
			Models:      factoryv1.TierStrings(map[string]string{"reasoning": "deepseek/deepseek-v4.1-flash", "fast": "google/gemini-3.8-flash"}),
			AgentModels: map[string]string{"reviewer": "openai/gpt-6.2-astra-pro"},
			Default:     true,
		},
	}
	anthropic := &factoryv1.ModelProvider{
		ObjectMeta: metav1.ObjectMeta{Name: "anthropic", Namespace: "default"},
		Spec: factoryv1.ModelProviderSpec{
			Type:      "anthropic",
			SecretRef: &factoryv1.SecretKeySelector{Name: "anthropic-api-key", Key: "api-key"},
			Models:    factoryv1.TierStrings(map[string]string{"reasoning": "claude-opus-4-5"}),
		},
	}
	resolver := resolverClient(t, openrouter, anthropic)
	ctx := context.Background()

	got, err := resolver.Resolve(ctx, "openrouter")
	if err != nil {
		t.Fatalf("resolve openrouter: %v", err)
	}
	if got.Name != "openrouter" || got.Type != "openai-compatible" ||
		got.BaseURL != "https://openrouter.ai/api/v1" || got.SecretRef.Name != "openrouter-api-key" ||
		!got.Default {
		t.Fatalf("resolved provider = %+v", got)
	}
	if got.Models["fast"] != "google/gemini-3.8-flash" || got.AgentModels["reviewer"] != "openai/gpt-6.2-astra-pro" {
		t.Fatalf("mappings = %+v / %+v", got.Models, got.AgentModels)
	}

	// List returns every provider, sorted by name, so the proxy's selection is deterministic.
	list, err := resolver.List(ctx)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(list) != 2 || list[0].Name != "anthropic" || list[1].Name != "openrouter" {
		t.Fatalf("list = %+v, want [anthropic openrouter]", list)
	}

	// A definition that is not there is a clear error (a proxy that names it fails).
	if _, err := resolver.Resolve(ctx, "does-not-exist"); err == nil {
		t.Fatal("resolving an unknown model provider should fail")
	}
}
