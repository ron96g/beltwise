package source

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

// AC-C1-1: Source is a definition CRD; the resolver reads the Source resource from the API server (never the
// filesystem), and a missing name is a clear error.
func TestAC_C1_1_K8sResolverReadsSourceResources(t *testing.T) {
	src := &factoryv1.Source{
		ObjectMeta: metav1.ObjectMeta{Name: "github-issues", Namespace: "default"},
		Spec: factoryv1.SourceSpec{
			Type: "github",
			Connection: &factoryv1.SourceConnection{
				Repo:      "ron96g/software-factory",
				SecretRef: &factoryv1.SecretKeySelector{Name: "github-token", Key: "token"},
			},
		},
	}
	resolver := resolverClient(t, src)
	ctx := context.Background()

	got, err := resolver.Resolve(ctx, "github-issues")
	if err != nil {
		t.Fatalf("resolve github-issues: %v", err)
	}
	if got.Name != "github-issues" || got.Type != "github" {
		t.Fatalf("resolved = %+v, want github-issues/github", got)
	}

	if _, err := resolver.Resolve(ctx, "does-not-exist"); err == nil {
		t.Fatal("resolving an unknown source should fail")
	}
}

// AC-C1-2: the Kubernetes-backed resolver returns the same port value the file resolver did (field parity) and lists
// the definition names, so the consumers (sync, comments, the poller) are unchanged.
func TestAC_C1_2_K8sResolverProjectsThePortValueAndListsNames(t *testing.T) {
	issues := &factoryv1.Source{
		ObjectMeta: metav1.ObjectMeta{Name: "github-issues", Namespace: "default"},
		Spec: factoryv1.SourceSpec{
			Type: "github",
			Connection: &factoryv1.SourceConnection{
				Repo:      "ron96g/software-factory",
				SecretRef: &factoryv1.SecretKeySelector{Name: "github-token", Key: "token"},
			},
			Sync: &factoryv1.SourceSync{
				Mode:          "poll",
				PollInterval:  "5m",
				Filter:        &factoryv1.SourceFilter{Labels: []string{"factory", "urgent"}},
				Bidirectional: true,
			},
			Defaults: &factoryv1.SourceDefaults{
				WorkflowRef:    &factoryv1.LocalRef{Name: "factory-plan"},
				RepositoryRefs: []factoryv1.LocalRef{{Name: "software-factory"}, {Name: "controlplane"}},
			},
		},
	}
	manual := &factoryv1.Source{
		ObjectMeta: metav1.ObjectMeta{Name: "manual", Namespace: "default"},
		Spec: factoryv1.SourceSpec{
			Type:     "manual",
			Defaults: &factoryv1.SourceDefaults{WorkflowRef: &factoryv1.LocalRef{Name: "factory-plan"}},
		},
	}
	resolver := resolverClient(t, issues, manual)
	ctx := context.Background()

	got, err := resolver.Resolve(ctx, "github-issues")
	if err != nil {
		t.Fatalf("resolve github-issues: %v", err)
	}
	if got.Type != "github" || got.Connection.Repo != "ron96g/software-factory" || got.Connection.Credential.Static.Name != "github-token" {
		t.Fatalf("connection = %+v (type %q)", got.Connection, got.Type)
	}
	if got.Sync.Mode != "poll" || got.Sync.PollInterval != "5m" || !got.Sync.Bidirectional {
		t.Fatalf("sync = %+v", got.Sync)
	}
	if len(got.Sync.Labels) != 2 || got.Sync.Labels[0] != "factory" || got.Sync.Labels[1] != "urgent" {
		t.Fatalf("labels = %v", got.Sync.Labels)
	}
	if got.Defaults.WorkflowRef != "factory-plan" {
		t.Fatalf("workflowRef = %q", got.Defaults.WorkflowRef)
	}
	if len(got.Defaults.RepositoryRefs) != 2 || got.Defaults.RepositoryRefs[0] != "software-factory" {
		t.Fatalf("repositoryRefs = %v", got.Defaults.RepositoryRefs)
	}

	// A minimal source projects to an empty (but named) value.
	bare, err := resolver.Resolve(ctx, "manual")
	if err != nil {
		t.Fatalf("resolve manual: %v", err)
	}
	if bare.Type != "manual" || bare.Connection.Repo != "" || bare.Sync.Bidirectional || bare.Defaults.WorkflowRef != "factory-plan" {
		t.Fatalf("manual = %+v", bare)
	}

	// The poller's listing capability returns the definition names, sorted.
	names, err := resolver.Names(ctx)
	if err != nil {
		t.Fatalf("names: %v", err)
	}
	if len(names) != 2 || names[0] != "github-issues" || names[1] != "manual" {
		t.Fatalf("names = %v, want [github-issues manual]", names)
	}
}
