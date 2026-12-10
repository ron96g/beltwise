package main

import (
	"context"
	nodev1 "k8s.io/api/node/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	fakeclient "sigs.k8s.io/controller-runtime/pkg/client/fake"
	"strings"
	"testing"

	"github.com/ron96g/beltwise/controlplane/internal/backend"
	"github.com/ron96g/beltwise/controlplane/internal/checks"
	"github.com/ron96g/beltwise/controlplane/internal/discussion"
	runtimepkg "github.com/ron96g/beltwise/controlplane/internal/runtime"
	"github.com/ron96g/beltwise/controlplane/internal/tokens"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
)

// AC-K1-4: the composition root registers fake and bwrap for runs and checks; the empty default is fake, bwrap keeps
// its preconditions, and an unknown backend is refused (behaviour unchanged by the registry refactor).
func TestAC_K1_4_CompositionRootRegistersFakeAndBwrap(t *testing.T) {
	providers, executors := providerRegistry(bwrapRunConfig{}, kubeRunConfig{}), checkExecutorRegistry(bwrapCheckConfig{}, kubeCheckConfig{})
	for _, names := range [][]string{providers.Names(), executors.Names()} {
		if strings.Join(names, ",") != "bwrap,fake,kubernetes" {
			t.Fatalf("registered = %v, want bwrap,fake,kubernetes", names)
		}
	}
	p, err := providers.Build(dataPlaneName(""))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := p.(*runtimepkg.Fake); !ok {
		t.Fatalf("default provider = %T, want the fake", p)
	}
	if e, err := executors.Build(dataPlaneName("")); err != nil {
		t.Fatal(err)
	} else if _, ok := e.(*checks.FakeExecutor); !ok {
		t.Fatalf("default executor = %T", e)
	}
	if _, err := providerRegistry(bwrapRunConfig{runner: "r"}, kubeRunConfig{}).Build("bwrap"); err == nil || !strings.Contains(err.Error(), "--services-socket") {
		t.Fatalf("bwrap without a socket: %v", err)
	}
	providers = providerRegistry(bwrapRunConfig{socket: "/tmp/s.sock", runner: "/r.ts", node: "/usr/bin/node", sessionsRoot: t.TempDir()}, kubeRunConfig{})
	executors = checkExecutorRegistry(bwrapCheckConfig{ingestRoot: "/m", node: "/usr/bin/node"}, kubeCheckConfig{})
	if p, err := providers.Build("bwrap"); err != nil {
		t.Fatal(err)
	} else if _, ok := p.(*backend.BwrapProvider); !ok {
		t.Fatalf("bwrap provider = %T", p)
	}
	if e, err := executors.Build("bwrap"); err != nil {
		t.Fatal(err)
	} else if b, ok := e.(*checks.BwrapExecutor); !ok || b.Root != "/m" {
		t.Fatalf("bwrap executor = %#v", e)
	}
	if _, err := executors.Build("nomad"); err == nil {
		t.Fatal("unknown backend accepted")
	}
}

// AC-K1-13: the kubernetes backend is registered for runs and checks: it refuses to start without its image, runtime
// URL and cluster or without the operator's --assert-networkpolicy-enforced, accepts any run namespace, builds a KubernetesProvider when configured, its check executor
// is a KubernetesExecutor (checks as pods, ADR-0187 §6) with a CheckRun reclaimer, and its discussions are pods
// (ADR-0187 Q7), never the fake.
func TestAC_K1_13_KubernetesBackendIsRegistered(t *testing.T) {
	if _, err := providerRegistry(bwrapRunConfig{}, kubeRunConfig{namespace: "factory-runs"}).Build("kubernetes"); err == nil ||
		!strings.Contains(err.Error(), "--runner-image") {
		t.Fatalf("unconfigured kubernetes backend: %v", err)
	}
	cfg := kubeRunConfig{namespace: "factory-runs", image: "factory/dataplane@sha256:abc", runtimeURL: "https://factory-runtime:8443",
		networkPolicyEnforced: true, client: fakeclient.NewClientBuilder().WithScheme(clientgoscheme.Scheme).Build()}.
		with(&rest.Config{Host: "https://127.0.0.1:1"}, clientgoscheme.Scheme, &backend.RunFiles{Root: t.TempDir()}, tokens.NewIssuer())
	p, err := providerRegistry(bwrapRunConfig{}, cfg).Build("kubernetes")
	if err != nil {
		t.Fatal(err)
	}
	kp, ok := p.(*backend.KubernetesProvider)
	if !ok || kp.Namespace != "factory-runs" || kp.Tokens == nil {
		t.Fatalf("kubernetes provider = %#v", p)
	}
	// Another run namespace is config/runs applied with it (ADR-0187 Q12): accepted.
	tenant := cfg
	tenant.namespace = "tenant-runs"
	if p, err := providerRegistry(bwrapRunConfig{}, tenant).Build("kubernetes"); err != nil || p.(*backend.KubernetesProvider).Namespace != "tenant-runs" {
		t.Fatalf("another run namespace: %v", err)
	}
	// Without the operator's assertion that NetworkPolicy is enforced, the backend refuses to start (ADR-0187 Q3).
	other := cfg
	other.networkPolicyEnforced = false
	if _, err := providerRegistry(bwrapRunConfig{}, other).Build("kubernetes"); err == nil || !strings.Contains(err.Error(), "--assert-networkpolicy-enforced") {
		t.Fatalf("no NetworkPolicy assertion: %v", err)
	}
	if _, err := checkExecutorRegistry(bwrapCheckConfig{}, kubeCheckConfig{kube: other}).Build("kubernetes"); err == nil {
		t.Fatal("the check executor started without the NetworkPolicy assertion")
	}
	e, err := checkExecutorRegistry(bwrapCheckConfig{}, kubeCheckConfig{kube: cfg, files: &backend.RunFiles{Root: t.TempDir()}, mirrorRoot: t.TempDir()}).Build("kubernetes")
	if err != nil {
		t.Fatal(err)
	}
	ke, ok := e.(*checks.KubernetesExecutor)
	if !ok || ke.Site.Namespace != "factory-runs" || ke.Tokens == nil {
		t.Fatalf("kubernetes check executor = %#v", e)
	}
	if _, ok := e.(checks.Reclaimer); !ok {
		t.Fatal("the kubernetes check executor does not reclaim deleted CheckRuns")
	}
	if _, err := e.Execute(context.Background(), checks.Request{}); err == nil {
		t.Fatal("the kubernetes check executor ran a check without a CheckRun identity")
	}
	if _, ok := discussionLauncher(p, &backend.RunFiles{Root: t.TempDir()}, &discussion.Relays{}).(*backend.KubernetesDiscussions); !ok {
		t.Fatal("a kubernetes factory does not launch discussions as pods")
	}
}

// AC-K2-2: the manager maps isolation classes to RuntimeClasses with --runtime-class (a malformed or unknown class is
// refused at startup) and lists the cluster's RuntimeClasses, so a class mapped to one the cluster lacks is refused
// at the first run rather than downgraded.
func TestAC_K2_2_RuntimeClassFlagAndStartupListing(t *testing.T) {
	c := fakeclient.NewClientBuilder().WithScheme(clientgoscheme.Scheme).WithObjects(
		&nodev1.RuntimeClass{ObjectMeta: metav1.ObjectMeta{Name: "gvisor"}, Handler: "runsc"}).Build()
	r, err := isolationResolver(c, "gvisor=gvisor,kata=kata-clh")
	if err != nil {
		t.Fatal(err)
	}
	if eff, err := r.Resolve("", "", false); err != nil || eff.Class != "gvisor" || eff.RuntimeClass != "gvisor" {
		t.Fatalf("default = %+v %v", eff, err)
	}
	if _, err := r.Resolve("kata", "", false); err == nil || !strings.Contains(err.Error(), `needs RuntimeClass "kata-clh"`) {
		t.Fatalf("kata without its RuntimeClass: %v", err)
	}
	if got := r.Servable(); len(got) != 2 || got[0] != "gvisor (RuntimeClass gvisor)" || !strings.HasPrefix(got[1], "runc") {
		t.Fatalf("servable = %v", got)
	}
	for _, bad := range []string{"gvisor", "firecracker=fc", "=x"} {
		if _, err := isolationResolver(c, bad); err == nil {
			t.Errorf("--runtime-class %q accepted", bad)
		}
	}
}

// AC-K4-5 (composition half): the cache flags are validated when the kubernetes check executor is built.
func TestAC_K4_5_CacheFlagsValidated(t *testing.T) {
	site := &backend.PodSite{Namespace: "factory-runs"}
	if c, err := (kubeRunConfig{cacheMode: "emptyDir"}).cacheClaims(site); c != nil || err != nil {
		t.Fatalf("emptyDir: %v %v", c, err)
	}
	c, err := (kubeRunConfig{cacheMode: "pvc", cacheAccessMode: "ReadWriteOnce", cacheSize: "5Gi", cacheStorageClass: "standard"}).cacheClaims(site)
	if err != nil || c == nil || c.Namespace != "factory-runs" || c.AccessMode != "ReadWriteOnce" || c.StorageClass != "standard" {
		t.Fatalf("pvc: %+v %v", c, err)
	}
	for _, bad := range []kubeRunConfig{
		{cacheMode: "hostPath", cacheAccessMode: "ReadWriteMany", cacheSize: "1Gi"},
		{cacheMode: "pvc", cacheAccessMode: "ReadOnlyMany", cacheSize: "1Gi"},
		{cacheMode: "pvc", cacheAccessMode: "ReadWriteMany", cacheSize: "0"},
		{cacheMode: "pvc", cacheAccessMode: "ReadWriteMany", cacheSize: "lots"},
	} {
		if _, err := bad.cacheClaims(site); err == nil {
			t.Errorf("%+v accepted", bad)
		}
	}
}
