package artifacttype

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

// AC-M14-1: ArtifactType is a definition CRD; the resolver reads the ArtifactType resources and compiles the JSON Schema
// an artifact's content is validated against.
func TestAC_M14_1_K8sResolverReadsArtifactTypeResources(t *testing.T) {
	plan := &factoryv1.ArtifactType{
		ObjectMeta: metav1.ObjectMeta{Name: "implementation-plan", Namespace: "default"},
		Spec: factoryv1.ArtifactTypeSpec{
			Format: "json",
			Schema: &factoryv1.ArtifactTypeSchema{
				Version:    "1",
				JSONSchema: runtime.RawExtension{Raw: []byte(`{"type":"object","required":["risks"],"properties":{"risks":{"type":"string"}}}`)},
			},
		},
	}
	markdown := &factoryv1.ArtifactType{
		ObjectMeta: metav1.ObjectMeta{Name: "spec", Namespace: "default"},
		Spec:       factoryv1.ArtifactTypeSpec{Format: "markdown"},
	}
	resolver := resolverClient(t, plan, markdown)
	ctx := context.Background()

	// A typed JSON artifact: format json and a compiled schema that validates content.
	got, err := resolver.Resolve(ctx, "implementation-plan")
	if err != nil {
		t.Fatalf("resolve implementation-plan: %v", err)
	}
	if got.Format != "json" || got.Schema == nil || got.Schema.Version != "1" {
		t.Fatalf("resolved = %+v, want json with a version-1 schema", got)
	}
	if len(got.Schema.Raw()) == 0 {
		t.Fatal("the schema's raw document is empty, so it cannot be delivered to the agent")
	}
	if err := got.Schema.ValidateJSON(`{"risks":"Low"}`); err != nil {
		t.Fatalf("conforming content rejected: %v", err)
	}
	if err := got.Schema.ValidateJSON(`{}`); err == nil {
		t.Fatal("non-conforming content accepted")
	}

	// A markdown type with no schema is resolved as-is.
	spec, err := resolver.Resolve(ctx, "spec")
	if err != nil {
		t.Fatalf("resolve spec: %v", err)
	}
	if spec.Format != "markdown" || spec.Schema != nil {
		t.Fatalf("spec = %+v, want markdown with no schema", spec)
	}

	// An unknown type is a clear error (a run that reports it fails).
	if _, err := resolver.Resolve(ctx, "does-not-exist"); err == nil {
		t.Fatal("resolving an unknown artifact type should fail")
	}
}
