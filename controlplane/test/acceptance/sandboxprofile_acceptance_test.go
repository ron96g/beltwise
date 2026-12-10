// Acceptance test for the session resolving a repository's SandboxProfile (C2, ADR-0116 §3).
// Registry: acceptance/criteria.yaml (ADR-0100, AGENTS.md rule 22).
package acceptance

import (
	"encoding/json"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/controller"
	"github.com/ron96g/beltwise/controlplane/internal/repository"
	runtimepkg "github.com/ron96g/beltwise/controlplane/internal/runtime"
	"github.com/ron96g/beltwise/controlplane/internal/sandboxprofile"
)

// AC-C2-4: the session resolves the SandboxProfile named by a repository's sandboxRef from the CR and carries the
// resolved profile in the run job; the boundary contract and the TypeScript port model the resolved profile.
func TestAC_C2_4_SessionResolvesTheRepositorySandboxProfile(t *testing.T) {
	repo := &factoryv1.Repository{
		ObjectMeta: metav1.ObjectMeta{Name: "shop-backend", Namespace: "default"},
		Spec: factoryv1.RepositorySpec{
			Git:        &factoryv1.RepositoryGit{URL: "https://example.com/shop-backend.git"},
			SandboxRef: &factoryv1.LocalRef{Name: "go-build"},
		},
	}
	profile := &factoryv1.SandboxProfile{
		ObjectMeta: metav1.ObjectMeta{Name: "go-build", Namespace: "default"},
		Spec: factoryv1.SandboxProfileSpec{
			Image:                 "docker.io/library/golang:1.26-bookworm",
			Resources:             &factoryv1.SandboxResources{CPU: "2", Memory: "4Gi", Pids: 512, Timeout: "30m"},
			Env:                   map[string]string{"GOTOOLCHAIN": "go1.26.11"},
			Network:               &factoryv1.SandboxNetwork{Mode: "allowlist", Allow: []string{"proxy.golang.org", "github.com"}},
			Filesystem:            &factoryv1.SandboxFilesystem{Workspace: "/workspace", RootReadOnly: true, Tmpfs: []string{"/tmp"}},
			User:                  "1000:1000",
			Isolation:             &factoryv1.SandboxIsolation{Class: "gvisor"},
			AcceptWeakerIsolation: true,
			Tools: []factoryv1.SandboxTool{
				{Name: "gotestsum", Provides: "bin/gotestsum", Via: factoryv1.SandboxToolVia{
					Type: "goInstall",
					With: runtime.RawExtension{Raw: []byte(`{"module":"gotest.tools/gotestsum@v1.13.0"}`)},
				}},
			},
		},
	}
	item := &factoryv1.WorkItem{
		ObjectMeta: metav1.ObjectMeta{Name: "item-1", Namespace: "default"},
		Spec:       factoryv1.WorkItemSpec{Title: "T", SourceRef: factoryv1.LocalRef{Name: "src"}},
	}
	run := agentRun("run-1")
	run.Spec.Seeds = []factoryv1.Seed{{Repository: "shop-backend", Commit: "abc123"}}

	c := testClient(t, testScheme(t), repo, profile, item, run)
	provider := runtimepkg.NewFake()
	r := &controller.AgentRunReconciler{
		Client:          c,
		Scheme:          testScheme(t),
		Provider:        provider,
		Repositories:    &repository.K8sResolver{Client: c, Namespace: "default"},
		SandboxProfiles: &sandboxprofile.K8sResolver{Client: c, Namespace: "default"},
	}
	reconcile(t, r, "run-1")

	got, ok := provider.SessionSpec("default", "item-1")
	if !ok {
		t.Fatal("the session was not provisioned")
	}
	p := got.Profile
	if p.Name != "go-build" || p.Image != "docker.io/library/golang:1.26-bookworm" ||
		p.Isolation.Class != "gvisor" || p.User != "1000:1000" {
		t.Fatalf("the run job's profile = %+v, want the resolved SandboxProfile", p)
	}
	if p.Env["GOTOOLCHAIN"] != "go1.26.11" {
		t.Fatalf("profile env = %+v", p.Env)
	}
	if p.Network.Mode != "allowlist" || len(p.Network.Allow) != 2 {
		t.Fatalf("profile network = %+v", p.Network)
	}
	if p.Filesystem.Workspace != "/workspace" || !p.Filesystem.RootReadOnly || len(p.Filesystem.Tmpfs) != 1 {
		t.Fatalf("profile filesystem = %+v", p.Filesystem)
	}
	// The boundary profile is not lossy: it carries the resolved resources and acceptWeakerIsolation too.
	if p.Resources.CPU != "2" || p.Resources.Memory != "4Gi" || p.Resources.Pids != 512 || p.Resources.Timeout != "30m" {
		t.Fatalf("profile resources = %+v", p.Resources)
	}
	if !p.AcceptWeakerIsolation {
		t.Fatalf("profile acceptWeakerIsolation = %v, want true", p.AcceptWeakerIsolation)
	}
	if len(p.Tools) != 1 || p.Tools[0].Name != "gotestsum" || p.Tools[0].ViaType != "goInstall" || len(p.Tools[0].With) == 0 {
		t.Fatalf("profile tools = %+v", p.Tools)
	}
	// The boundary carries a tool's `with` as a JSON object, never base64 (the contract shows an object): marshaling
	// the resolved profile — what the bwrap provider writes to profile.json — must emit the object verbatim.
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"with":{"module":"gotest.tools/gotestsum@v1.13.0"}`) {
		t.Fatalf("the boundary profile did not carry `with` as a JSON object: %s", raw)
	}
	if strings.Contains(string(raw), "eyJtb2R1bGUi") { // base64 of {"module":…
		t.Fatalf("the boundary profile carried `with` as base64: %s", raw)
	}

	// A repository that names no profile yields an empty profile: the session carries nothing (the data plane applies
	// its default).
	bare := &factoryv1.Repository{
		ObjectMeta: metav1.ObjectMeta{Name: "bare", Namespace: "default"},
		Spec:       factoryv1.RepositorySpec{Git: &factoryv1.RepositoryGit{URL: "https://example.com/bare.git"}},
	}
	if err := c.Create(t.Context(), bare); err != nil {
		t.Fatal(err)
	}
	run2 := agentRun("run-2")
	run2.Spec.WorkItemRef = factoryv1.LocalRef{Name: "item-2"}
	run2.Spec.Seeds = []factoryv1.Seed{{Repository: "bare", Commit: "abc123"}}
	if err := c.Create(t.Context(), run2); err != nil {
		t.Fatal(err)
	}
	reconcile(t, r, "run-2")
	got2, ok := provider.SessionSpec("default", "item-2")
	if !ok {
		t.Fatal("the session was not provisioned for run-2")
	}
	if !got2.Profile.IsEmpty() {
		t.Fatalf("a repository with no sandboxRef carried a profile: %+v", got2.Profile)
	}
}

// AC-C2-4: a repository that declares a `sandboxRef` the control plane cannot resolve fails the run — the sandbox is
// never silently weakened to the data plane's default (ADR-0116 §3).
func TestAC_C2_4_UnresolvedSandboxRefFailsTheRun(t *testing.T) {
	repo := &factoryv1.Repository{
		ObjectMeta: metav1.ObjectMeta{Name: "missing-profile-repo", Namespace: "default"},
		Spec: factoryv1.RepositorySpec{
			Git:        &factoryv1.RepositoryGit{URL: "https://example.com/missing.git"},
			SandboxRef: &factoryv1.LocalRef{Name: "does-not-exist"},
		},
	}
	item := &factoryv1.WorkItem{
		ObjectMeta: metav1.ObjectMeta{Name: "item-3", Namespace: "default"},
		Spec:       factoryv1.WorkItemSpec{Title: "T", SourceRef: factoryv1.LocalRef{Name: "src"}},
	}
	run := agentRun("run-3")
	run.Spec.WorkItemRef = factoryv1.LocalRef{Name: "item-3"}
	run.Spec.Seeds = []factoryv1.Seed{{Repository: "missing-profile-repo", Commit: "abc123"}}

	c := testClient(t, testScheme(t), repo, item, run)
	provider := runtimepkg.NewFake()
	r := &controller.AgentRunReconciler{
		Client:          c,
		Scheme:          testScheme(t),
		Provider:        provider,
		Repositories:    &repository.K8sResolver{Client: c, Namespace: "default"},
		SandboxProfiles: &sandboxprofile.K8sResolver{Client: c, Namespace: "default"},
	}
	reconcile(t, r, "run-3")

	got := getRun(t, c, "run-3")
	if got.Status.Phase != factoryv1.RunFailed {
		t.Fatalf("phase = %q, want %q", got.Status.Phase, factoryv1.RunFailed)
	}
	if !strings.Contains(got.Status.Message, "does-not-exist") {
		t.Fatalf("failure message does not name the unresolved profile: %q", got.Status.Message)
	}
	// The run never started: the declared sandbox was not silently replaced by the data plane's default.
	if _, ok := provider.SessionSpec("default", "item-3"); ok {
		t.Fatal("the session was provisioned despite an unresolvable sandboxRef")
	}
}
