package acceptance

import (
	"context"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/backend"
	"github.com/ron96g/beltwise/controlplane/internal/checks"
	"github.com/ron96g/beltwise/controlplane/internal/controller"
	"github.com/ron96g/beltwise/controlplane/internal/repository"
	runtimepkg "github.com/ron96g/beltwise/controlplane/internal/runtime"
	"github.com/ron96g/beltwise/controlplane/internal/sandboxprofile"
	"github.com/ron96g/beltwise/controlplane/internal/tokens"
)

const k5Image = "factory-runner-go:dev"

func k5Profile() runtimepkg.SandboxProfile {
	return runtimepkg.SandboxProfile{Name: "go-build", Image: k5Image, Env: map[string]string{"GOTOOLCHAIN": "local"},
		Caches: []runtimepkg.SandboxCache{{Name: "gomod", Env: "GOMODCACHE"}, {Name: "go-build", Env: "GOCACHE", RunAccess: runtimepkg.CacheRunScratch}}}
}

func k5Start(t *testing.T, p *backend.KubernetesProvider, name string, profile runtimepkg.SandboxProfile) runtimepkg.Run {
	t.Helper()
	session, _ := p.Create(context.Background(), runtimepkg.SessionSpec{Namespace: "default", WorkItem: "item-1", Profile: profile})
	run, err := session.StartRun(context.Background(), k1Spec(name, name+"-uid", "", ""), runtimepkg.Secrets{ToolToken: "t"})
	if err != nil {
		t.Fatal(err)
	}
	return run
}

func k5Container(pod *corev1.Pod, name string) corev1.Container {
	for _, c := range append(append([]corev1.Container{}, pod.Spec.InitContainers...), pod.Spec.Containers...) {
		if c.Name == name {
			return c
		}
	}
	return corev1.Container{}
}

func k5Env(c corev1.Container) map[string]string {
	env := map[string]string{}
	for _, e := range c.Env {
		env[e.Name] = e.Value
	}
	return env
}

// AC-K5-1: the runner container runs in the profile's image; the workspace init container keeps the runner image; no
// profile image → the runner image.
func TestAC_K5_1_RunUsesProfileImage(t *testing.T) {
	c := definitionClient(t)
	ns := k1RunNamespace(t, c)
	p := k1Provider(c, ns, &backend.RunFiles{Root: t.TempDir()}, &k1Logs{}, tokens.NewIssuer())
	k5Start(t, p, "k5-img", k5Profile())
	k5Start(t, p, "k5-plain", runtimepkg.SandboxProfile{Name: "plain"})
	var pod corev1.Pod
	k1Get(t, c, ns, "k5-img-runner", &pod)
	if got := k5Container(&pod, "runner").Image; got != k5Image {
		t.Fatalf("runner image = %q, want the profile's", got)
	}
	if got := k5Container(&pod, "workspace").Image; got != p.Image {
		t.Fatalf("workspace init image = %q, want the runner image", got)
	}
	k1Get(t, c, ns, "k5-plain-runner", &pod)
	if got := k5Container(&pod, "runner").Image; got != p.Image {
		t.Fatalf("runner image without a profile image = %q", got)
	}
}

// AC-K5-2: the shared claim read-only at /cache, scratch caches writable per pod, no claim → emptyDirs, no network.
func TestAC_K5_2_RunCachesReadOnly(t *testing.T) {
	c := definitionClient(t)
	ns := k1RunNamespace(t, c)
	p := k1Provider(c, ns, &backend.RunFiles{Root: t.TempDir()}, &k1Logs{}, tokens.NewIssuer())
	p.Caches = &checks.CacheClaims{Client: c, Namespace: ns, StorageClass: "standard", AccessMode: corev1.ReadWriteOnce, Size: resource.MustParse("5Gi")}
	k5Start(t, p, "k5-cache", k5Profile())
	var pod corev1.Pod
	k1Get(t, c, ns, "k5-cache-runner", &pod)
	runner := k5Container(&pod, "runner")
	env := k5Env(runner)
	if env["GOMODCACHE"] != "/cache/gomod" || env["GOCACHE"] != "/scratch/go-build" {
		t.Fatalf("cache env = %v", env)
	}
	for k := range env {
		if strings.Contains(strings.ToLower(k), "proxy") {
			t.Fatalf("a run got proxy env %s", k)
		}
	}
	mounts := map[string]corev1.VolumeMount{}
	for _, m := range runner.VolumeMounts {
		mounts[m.MountPath] = m
	}
	if m, ok := mounts["/cache"]; !ok || !m.ReadOnly {
		t.Fatalf("/cache mount = %+v, want read-only", m)
	}
	if m, ok := mounts["/scratch/go-build"]; !ok || m.ReadOnly {
		t.Fatalf("scratch mount = %+v, want writable", m)
	}
	for _, v := range pod.Spec.Volumes {
		if v.Name == "cache" && (v.PersistentVolumeClaim == nil || v.PersistentVolumeClaim.ClaimName != checks.CacheClaimName("go-build") || !v.PersistentVolumeClaim.ReadOnly) {
			t.Fatalf("cache volume = %+v", v)
		}
	}
	if len(k5Container(&pod, "workspace").VolumeMounts) == len(runner.VolumeMounts) {
		t.Fatal("the init container got the caches")
	}

	// Without shared caches: every cache a writable emptyDir.
	p.Caches = nil
	k5Start(t, p, "k5-nocache", k5Profile())
	k1Get(t, c, ns, "k5-nocache-runner", &pod)
	runner = k5Container(&pod, "runner")
	if env := k5Env(runner); env["GOMODCACHE"] != "/scratch/gomod" {
		t.Fatalf("no-claim env = %v", env)
	}
	for _, v := range pod.Spec.Volumes {
		if v.PersistentVolumeClaim != nil {
			t.Fatal("a claim without shared caches")
		}
	}
}

// AC-K5-3: the image is reported (also after a reattach) and recorded in status.image by the controller.
func TestAC_K5_3_StatusRecordsImage(t *testing.T) {
	c := definitionClient(t)
	ns := k1RunNamespace(t, c)
	issuer := tokens.NewIssuer()
	p := k1Provider(c, ns, &backend.RunFiles{Root: t.TempDir()}, &k1Logs{}, issuer)
	run := k5Start(t, p, "k5-rep", k5Profile())
	if got := run.(runtimepkg.ImageReporter).Image(); got != k5Image {
		t.Fatalf("reported image = %q", got)
	}
	again := k5Start(t, k1Provider(c, ns, p.Files, &k1Logs{}, issuer), "k5-rep", k5Profile())
	if got := again.(runtimepkg.ImageReporter).Image(); got != k5Image {
		t.Fatalf("reattached image = %q", got)
	}

	ctx := context.Background()
	profiles := &sandboxprofile.MemoryResolver{Profiles: map[string]sandboxprofile.SandboxProfile{
		"go-build": {Name: "go-build", Image: k5Image}}}
	repos := &repository.MemoryResolver{Repos: map[string]repository.Repository{"app": {Name: "app", SandboxRef: "go-build"}}}
	r := &controller.AgentRunReconciler{Client: c, Scheme: c.Scheme(), Provider: p, Tokens: issuer, Repositories: repos, SandboxProfiles: profiles}
	ar := &factoryv1.AgentRun{ObjectMeta: metav1.ObjectMeta{Name: "k5-ctrl", Namespace: "default"}, Spec: factoryv1.AgentRunSpec{
		WorkItemRef: factoryv1.LocalRef{Name: "item-1"}, AgentRef: factoryv1.LocalRef{Name: "developer"}, Stage: "s", Step: "s",
		MaxSteps: 5, TTLSeconds: 60, Seeds: []factoryv1.Seed{{Repository: "app", Commit: "abc"}}}}
	if err := c.Create(ctx, ar); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		_, _ = r.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: "k5-ctrl"}})
	}
	var got factoryv1.AgentRun
	_ = c.Get(ctx, types.NamespacedName{Namespace: "default", Name: "k5-ctrl"}, &got)
	if got.Status.Image != k5Image {
		t.Fatalf("status.image = %q (phase %s, %s)", got.Status.Image, got.Status.Phase, got.Status.Message)
	}
}

// AC-K5-4: a profile-image pod that ends without a result is an infrastructure failure naming the image and ADR-0204.
func TestAC_K5_4_MissingRunnerIsInfrastructure(t *testing.T) {
	c := definitionClient(t)
	ns := k1RunNamespace(t, c)
	p := k1Provider(c, ns, &backend.RunFiles{Root: t.TempDir()}, &k1Logs{}, tokens.NewIssuer())
	now := time.Now()
	p.Now = func() time.Time { return now }
	run := k5Start(t, p, "k5-bad", k5Profile())
	k1SetPhase(t, c, ns, "k5-bad-runner", corev1.PodFailed)
	_, _, _ = run.Poll(context.Background())
	now = now.Add(time.Hour)
	res, done, err := run.Poll(context.Background())
	if err != nil || !done || res.FailureClass != runtimepkg.FailureInfrastructure ||
		!strings.Contains(res.Message, k5Image) || !strings.Contains(res.Message, "FROM the runner image") {
		t.Fatalf("result = %+v done=%v err=%v", res, done, err)
	}
}
