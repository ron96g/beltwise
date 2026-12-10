package sandboxprofile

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

// AC-C2-3: SandboxProfile is a definition CRD; the resolver reads the SandboxProfile resource from the API server
// (never the filesystem), projecting its image, env, tools, network, isolation, user and filesystem; a missing name is
// a clear error.
func TestAC_C2_3_K8sResolverReadsSandboxProfileResources(t *testing.T) {
	goBuild := &factoryv1.SandboxProfile{
		ObjectMeta: metav1.ObjectMeta{Name: "go-build", Namespace: "default"},
		Spec: factoryv1.SandboxProfileSpec{
			Image:     "docker.io/library/golang:1.26-bookworm",
			Resources: &factoryv1.SandboxResources{CPU: "4", Memory: "8Gi", Pids: 1024, Timeout: "60m"},
			Env:       map[string]string{"GOPROXY": "https://proxy.golang.org,direct", "GOTOOLCHAIN": "go1.26.11"},
			Tools: []factoryv1.SandboxTool{
				{Name: "gotestsum", Provides: "bin/gotestsum", Via: factoryv1.SandboxToolVia{
					Type: "goInstall",
					With: runtime.RawExtension{Raw: []byte(`{"module":"gotest.tools/gotestsum@v1.13.0"}`)},
				}},
			},
			Network:               &factoryv1.SandboxNetwork{Mode: "allowlist", Allow: []string{"proxy.golang.org", "github.com"}},
			Filesystem:            &factoryv1.SandboxFilesystem{Workspace: "/workspace", RootReadOnly: true, Tmpfs: []string{"/tmp"}},
			User:                  "1000:1000",
			Isolation:             &factoryv1.SandboxIsolation{Class: "gvisor"},
			AcceptWeakerIsolation: true,
		},
	}
	resolver := resolverClient(t, goBuild)
	ctx := context.Background()

	got, err := resolver.Resolve(ctx, "go-build")
	if err != nil {
		t.Fatalf("resolve go-build: %v", err)
	}
	if got.Name != "go-build" || got.Image != "docker.io/library/golang:1.26-bookworm" ||
		got.Isolation.Class != "gvisor" || got.User != "1000:1000" || !got.AcceptWeakerIsolation {
		t.Fatalf("resolved profile = %+v", got)
	}
	if got.Env["GOTOOLCHAIN"] != "go1.26.11" {
		t.Fatalf("env = %+v", got.Env)
	}
	if got.Network.Mode != "allowlist" || len(got.Network.Allow) != 2 {
		t.Fatalf("network = %+v", got.Network)
	}
	if got.Filesystem.Workspace != "/workspace" || !got.Filesystem.RootReadOnly || len(got.Filesystem.Tmpfs) != 1 {
		t.Fatalf("filesystem = %+v", got.Filesystem)
	}
	if got.Resources.CPU != "4" || got.Resources.Timeout != "60m" {
		t.Fatalf("resources = %+v", got.Resources)
	}
	if len(got.Tools) != 1 || got.Tools[0].Name != "gotestsum" || got.Tools[0].ViaType != "goInstall" ||
		len(got.Tools[0].With) == 0 {
		t.Fatalf("tools = %+v", got.Tools)
	}

	// A definition that is not there is a clear error (a session that names it fails).
	if _, err := resolver.Resolve(ctx, "does-not-exist"); err == nil {
		t.Fatal("resolving an unknown sandbox profile should fail")
	}
}
