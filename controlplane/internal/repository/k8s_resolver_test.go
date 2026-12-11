package repository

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

// AC-C1-1: Repository is a definition CRD; the resolver reads the Repository resource from the API server (never the
// filesystem), and a missing name is a clear error.
func TestAC_C1_1_K8sResolverReadsRepositoryResources(t *testing.T) {
	repo := &factoryv1.Repository{
		ObjectMeta: metav1.ObjectMeta{Name: "shop-backend", Namespace: "default"},
		Spec: factoryv1.RepositorySpec{
			Local: &factoryv1.RepositoryLocal{Path: "/src/shop-backend"},
			Git: &factoryv1.RepositoryGit{
				URL:           "https://example.com/shop-backend.git",
				DefaultBranch: "main",
				SecretRef:     &factoryv1.SecretKeySelector{Name: "github-token", Key: "token"},
			},
			Workspace: &factoryv1.RepositoryWorkspace{BaseRef: "origin/main", Setup: []string{"npm ci"}},
			Checks: map[string]factoryv1.RepositoryCheck{
				"unit-tests": {Command: "make test", TimeoutMs: 600000},
			},
		},
	}
	resolver := resolverClient(t, repo)
	ctx := context.Background()

	got, err := resolver.Resolve(ctx, "shop-backend")
	if err != nil {
		t.Fatalf("resolve shop-backend: %v", err)
	}
	if got.Name != "shop-backend" {
		t.Fatalf("name = %q, want shop-backend", got.Name)
	}

	// A definition that is not there is a clear error (a workspace/check that names it fails).
	if _, err := resolver.Resolve(ctx, "does-not-exist"); err == nil {
		t.Fatal("resolving an unknown repository should fail")
	}
}

// AC-C1-2: the Kubernetes-backed resolver returns the same port value the file resolver did (field parity), so the
// consumers (workspace preparation, checks) are unchanged.
func TestAC_C1_2_K8sResolverProjectsThePortValue(t *testing.T) {
	repo := &factoryv1.Repository{
		ObjectMeta: metav1.ObjectMeta{Name: "shop-backend", Namespace: "default"},
		Spec: factoryv1.RepositorySpec{
			Local: &factoryv1.RepositoryLocal{Path: "/src/shop-backend"},
			Git: &factoryv1.RepositoryGit{
				URL:           "https://example.com/shop-backend.git",
				DefaultBranch: "main",
				SecretRef:     &factoryv1.SecretKeySelector{Name: "github-token", Key: "token"},
			},
			Workspace: &factoryv1.RepositoryWorkspace{BaseRef: "origin/main", Setup: []string{"npm ci", "npm run build"}},
			Checks: map[string]factoryv1.RepositoryCheck{
				"build":      {Command: "make build"},
				"unit-tests": {Command: "make test", TimeoutMs: 600000, ResultFormat: "node-test-tap", Scoped: true},
			},
		},
	}
	resolver := resolverClient(t, repo)

	got, err := resolver.Resolve(context.Background(), "shop-backend")
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if got.LocalPath != "/src/shop-backend" ||
		got.GitURL != "https://example.com/shop-backend.git" ||
		got.DefaultBranch != "main" ||
		got.BaseRef != "origin/main" {
		t.Fatalf("resolved repository = %+v", got)
	}
	if len(got.Setup) != 2 || got.Setup[0] != "npm ci" || got.Setup[1] != "npm run build" {
		t.Fatalf("setup = %v", got.Setup)
	}
	if got.Checks["build"] != (Check{Command: "make build"}) {
		t.Fatalf("build check = %+v", got.Checks["build"])
	}
	if got.Checks["unit-tests"] != (Check{Command: "make test", TimeoutMs: 600000, Scoped: true}) {
		t.Fatalf("unit-tests check = %+v", got.Checks["unit-tests"])
	}
}

// A Repository with no local/git/workspace resolves to an empty (but named) value, not a panic.
func TestK8sResolverHandlesAnEmptySpec(t *testing.T) {
	resolver := resolverClient(t, &factoryv1.Repository{
		ObjectMeta: metav1.ObjectMeta{Name: "bare", Namespace: "default"},
	})
	got, err := resolver.Resolve(context.Background(), "bare")
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if got.Name != "bare" || got.LocalPath != "" || got.GitURL != "" || got.Checks != nil {
		t.Fatalf("resolved = %+v, want a bare named value", got)
	}
}

// AC-C5-2 (field parity): the resolver projects the repository's git secretRef name (never the value) so the workspace
// preparer can authenticate a private remote clone (ADR-0120, rule 16).
func TestAC_C5_2_ResolverProjectsGitSecretRef(t *testing.T) {
	resolver := resolverClient(t, &factoryv1.Repository{
		ObjectMeta: metav1.ObjectMeta{Name: "private", Namespace: "default"},
		Spec: factoryv1.RepositorySpec{
			Git: &factoryv1.RepositoryGit{
				URL:           "https://github.com/acme/private.git",
				DefaultBranch: "main",
				SecretRef:     &factoryv1.SecretKeySelector{Name: "github-token", Key: "token"},
			},
		},
	})
	got, err := resolver.Resolve(context.Background(), "private")
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if got.GitURL != "https://github.com/acme/private.git" || got.GitCredential.Static.Name != "github-token" || got.GitCredential.Static.Key != "token" {
		t.Fatalf("resolved = %+v, want the git url and the secretRef name", got)
	}
}
