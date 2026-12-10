package acceptance

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	nodev1 "k8s.io/api/node/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/backend"
	"github.com/ron96g/beltwise/controlplane/internal/checks"
	"github.com/ron96g/beltwise/controlplane/internal/controller"
	"github.com/ron96g/beltwise/controlplane/internal/discussion"
	"github.com/ron96g/beltwise/controlplane/internal/isolation"
	"github.com/ron96g/beltwise/controlplane/internal/repository"
	runtimepkg "github.com/ron96g/beltwise/controlplane/internal/runtime"
	"github.com/ron96g/beltwise/controlplane/internal/sandboxprofile"
	"github.com/ron96g/beltwise/controlplane/internal/tokens"
	"github.com/ron96g/beltwise/controlplane/internal/transcript"
	"github.com/ron96g/beltwise/controlplane/internal/ui"
)

// k2RuntimeClasses creates the RuntimeClasses a kind cluster with gVisor and Kata has (envtest admits a pod's
// runtimeClassName only if it exists) and returns a resolver as the manager builds it at startup.
func k2RuntimeClasses(t *testing.T, c client.Client) *isolation.Resolver {
	t.Helper()
	for name, handler := range map[string]string{"gvisor": "runsc", "kata-clh": "kata-clh"} {
		rc := &nodev1.RuntimeClass{ObjectMeta: metav1.ObjectMeta{Name: name}, Handler: handler}
		if err := c.Create(context.Background(), rc); err != nil && !apierrors.IsAlreadyExists(err) {
			t.Fatal(err)
		}
	}
	return &isolation.Resolver{Mapping: map[string]string{"gvisor": "gvisor", "kata": "kata-clh"},
		Available: map[string]bool{"gvisor": true, "kata-clh": true}}
}

// AC-K2-1: isolation classes are a registry (gvisor, kata, runc): a profile without a class gets gvisor; the
// deployment's mapping and a profile's RuntimeClass override name the RuntimeClass; runc needs acceptWeakerIsolation; an
// unknown class or one whose RuntimeClass the cluster lacks is refused with a readable reason — never downgraded.
func TestAC_K2_1_IsolationClassRegistry(t *testing.T) {
	for _, n := range []string{"gvisor", "kata", "runc"} {
		if _, ok := isolation.Lookup(n); !ok {
			t.Fatalf("class %s is not registered", n)
		}
	}
	func() {
		defer func() {
			if recover() == nil {
				t.Error("registering gvisor twice did not panic")
			}
		}()
		isolation.Register(isolation.Class{Name: "gvisor"})
	}()
	r := &isolation.Resolver{Mapping: map[string]string{"kata": "kata-clh"}, Available: map[string]bool{"gvisor": true, "kata-clh": true, "custom": true}}
	cases := []struct {
		class, override string
		weaker          bool
		want            isolation.Effective
		refused         string
	}{
		{"", "", false, isolation.Effective{Class: "gvisor", RuntimeClass: "gvisor"}, ""},
		{"kata", "", false, isolation.Effective{Class: "kata", RuntimeClass: "kata-clh"}, ""},
		{"gvisor", "custom", false, isolation.Effective{Class: "gvisor", RuntimeClass: "custom"}, ""},
		{"runc", "", true, isolation.Effective{Class: "runc"}, ""},
		{"runc", "", false, isolation.Effective{}, `isolation class "runc" shares the host kernel; the sandbox profile must set acceptWeakerIsolation: true`},
		{"firecracker", "", true, isolation.Effective{}, `isolation class "firecracker" is not known`},
		{"gvisor", "missing", false, isolation.Effective{}, `isolation class "gvisor" needs RuntimeClass "missing", which this cluster does not have`},
	}
	for _, tc := range cases {
		got, err := r.Resolve(tc.class, tc.override, tc.weaker)
		if tc.refused != "" {
			if !errors.Is(err, isolation.ErrRefused) || !strings.Contains(err.Error(), tc.refused) {
				t.Errorf("%q/%q: err = %v, want a refusal %q", tc.class, tc.override, err, tc.refused)
			}
			continue
		}
		if err != nil || got.Class != tc.want.Class || got.RuntimeClass != tc.want.RuntimeClass {
			t.Errorf("%q/%q: %+v %v, want %+v", tc.class, tc.override, got, err, tc.want)
		}
	}
	if _, err := isolation.ParseMapping("gvisor=gvisor,kata=kata-clh"); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"gvisor", "firecracker=fc"} {
		if _, err := isolation.ParseMapping(bad); err == nil {
			t.Errorf("--runtime-class %q accepted", bad)
		}
	}
}

// AC-K2-3: a runner pod runs under the RuntimeClass of its profile's isolation class — gvisor when the profile declares
// none, kata through the deployment's mapping — and the AgentRun records `status.isolation`; a class the cluster cannot
// serve is refused before anything is created and the run fails as an infrastructure failure naming the class.
func TestAC_K2_3_RunnerPodIsolation(t *testing.T) {
	c := definitionClient(t)
	ns := k1RunNamespace(t, c)
	resolver := k2RuntimeClasses(t, c)
	issuer := tokens.NewIssuer()
	p := k1Provider(c, ns, &backend.RunFiles{Root: t.TempDir()}, &k1Logs{}, issuer)
	p.Isolation = resolver
	ctx := context.Background()

	start := func(name string, profile runtimepkg.SandboxProfile) (runtimepkg.Run, error) {
		session, _ := p.Create(ctx, runtimepkg.SessionSpec{Namespace: "default", WorkItem: "item-1", Profile: profile})
		return session.StartRun(ctx, k1Spec(name, name+"-uid", "", ""), runtimepkg.Secrets{ToolToken: "t"})
	}
	run, err := start("k2-default", runtimepkg.SandboxProfile{})
	if err != nil {
		t.Fatal(err)
	}
	var pod corev1.Pod
	k1Get(t, c, ns, "k2-default-runner", &pod)
	if pod.Spec.RuntimeClassName == nil || *pod.Spec.RuntimeClassName != "gvisor" || pod.Labels[backend.LabelIsolationClass] != "gvisor" {
		t.Fatalf("default runner pod: runtimeClassName %v, labels %v", pod.Spec.RuntimeClassName, pod.Labels)
	}
	if class, rc := run.(runtimepkg.IsolationReporter).Isolation(); class != "gvisor" || rc != "gvisor" {
		t.Fatalf("reported isolation = %s/%s", class, rc)
	}
	if _, err := start("k2-kata", runtimepkg.SandboxProfile{Isolation: &runtimepkg.SandboxIsolation{Class: "kata"}}); err != nil {
		t.Fatal(err)
	}
	k1Get(t, c, ns, "k2-kata-runner", &pod)
	if pod.Spec.RuntimeClassName == nil || *pod.Spec.RuntimeClassName != "kata-clh" {
		t.Fatalf("kata runner pod runtimeClassName = %v", pod.Spec.RuntimeClassName)
	}
	_, err = start("k2-refused", runtimepkg.SandboxProfile{Isolation: &runtimepkg.SandboxIsolation{Class: "gvisor", RuntimeClassName: "gvisor-tpu"}})
	if !errors.Is(err, runtimepkg.ErrInfrastructure) || !strings.Contains(err.Error(), `needs RuntimeClass "gvisor-tpu"`) {
		t.Fatalf("an unservable class: %v", err)
	}
	if !k1Gone(t, c, ns, "k2-refused-runner", &corev1.Pod{}) || !k1Gone(t, c, ns, "k2-refused-runner-token", &corev1.Secret{}) {
		t.Fatal("a refused run created objects")
	}

	// Through the controller: the run's status records the isolation, or the refusal as an infrastructure failure.
	profiles := &sandboxprofile.MemoryResolver{Profiles: map[string]sandboxprofile.SandboxProfile{
		"weak": {Name: "weak", Isolation: sandboxprofile.Isolation{Class: "runc"}}}}
	repos := &repository.MemoryResolver{Repos: map[string]repository.Repository{
		"plain": {Name: "plain"}, "weak": {Name: "weak", SandboxRef: "weak"}}}
	r := &controller.AgentRunReconciler{Client: c, Scheme: c.Scheme(), Provider: p, Tokens: issuer,
		Repositories: repos, SandboxProfiles: profiles}
	for _, tc := range []struct{ name, repo string }{{"k2-ctrl-ok", "plain"}, {"k2-ctrl-weak", "weak"}} {
		run := &factoryv1.AgentRun{ObjectMeta: metav1.ObjectMeta{Name: tc.name, Namespace: "default"}, Spec: factoryv1.AgentRunSpec{
			WorkItemRef: factoryv1.LocalRef{Name: "item-1"}, AgentRef: factoryv1.LocalRef{Name: "developer"}, Stage: "s", Step: "s",
			MaxSteps: 5, TTLSeconds: 60, Seeds: []factoryv1.Seed{{Repository: tc.repo, Commit: "abc"}}}}
		if err := c.Create(ctx, run); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 3; i++ {
			_, _ = r.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: tc.name}})
		}
	}
	var ok, weak factoryv1.AgentRun
	_ = c.Get(ctx, types.NamespacedName{Namespace: "default", Name: "k2-ctrl-ok"}, &ok)
	if ok.Status.Isolation == nil || ok.Status.Isolation.Class != "gvisor" || ok.Status.Isolation.RuntimeClass != "gvisor" {
		t.Fatalf("status.isolation = %+v (phase %s, %s)", ok.Status.Isolation, ok.Status.Phase, ok.Status.Message)
	}
	_ = c.Get(ctx, types.NamespacedName{Namespace: "default", Name: "k2-ctrl-weak"}, &weak)
	reason := ""
	for _, cond := range weak.Status.Conditions {
		if cond.Type == "Ready" {
			reason = cond.Reason
		}
	}
	if weak.Status.Phase != factoryv1.RunFailed || reason != "InfrastructureFailure" || !strings.Contains(weak.Status.Message, `isolation class "runc"`) {
		t.Fatalf("a runc profile without acceptWeakerIsolation: phase %s reason %s message %q", weak.Status.Phase, reason, weak.Status.Message)
	}
}

// AC-K2-4: a check pod runs under its profile's isolation (gvisor by default): the evidence header states it and the
// CheckRun records `status.isolation`; a profile whose class cannot be served fails the CheckRun as an infrastructure
// failure with the reason, and no pod is created.
func TestAC_K2_4_CheckPodIsolation(t *testing.T) {
	r := k1Checks(t)
	r.exec.Site.Isolation = k2RuntimeClasses(t, r.c)
	r.logs.set("k2-check-check", "ok\n", "")
	done := r.start(context.Background(), checks.Request{Name: "k2-check", UID: "u", Namespace: "default", Commit: r.commit, Command: "true"})
	pod := k1WaitPod(t, r.c, r.ns, "k2-check-check")
	if pod.Spec.RuntimeClassName == nil || *pod.Spec.RuntimeClassName != "gvisor" {
		t.Fatalf("check pod runtimeClassName = %v", pod.Spec.RuntimeClassName)
	}
	k1PodPhase(t, r.c, r.ns, "k2-check-check", corev1.PodSucceeded, "", k1Exited(0), k1Exited(0))
	out := k1Wait(t, done)
	if out.err != nil || out.res.IsolationClass != "gvisor" || out.res.RuntimeClass != "gvisor" ||
		!strings.Contains(out.res.Log, "=== sandbox isolation: gvisor (RuntimeClass gvisor) ===") {
		t.Fatalf("result %+v %v", out.res, out.err)
	}
	if _, err := r.exec.Execute(context.Background(), checks.Request{Name: "k2-weak", UID: "u", Namespace: "default", Commit: r.commit, Command: "true",
		Profile: backend.Profile{Name: "weak", IsolationClass: "runc"}}); err == nil || !strings.Contains(err.Error(), "acceptWeakerIsolation") {
		t.Fatalf("a runc profile without acceptWeakerIsolation: %v", err)
	}
	if !k1Gone(t, r.c, r.ns, "k2-weak-check", &corev1.Pod{}) {
		t.Fatal("a refused check created a pod")
	}

	// Through the controller: status.isolation, and the refusal as an infrastructure failure.
	store := transcript.NewMemory()
	profiles := &sandboxprofile.MemoryResolver{Profiles: map[string]sandboxprofile.SandboxProfile{
		"weak": {Name: "weak", Isolation: sandboxprofile.Isolation{Class: "runc"}}}}
	repos := &repository.MemoryResolver{Repos: map[string]repository.Repository{
		"plain": {Name: "plain", Checks: map[string]repository.Check{"build": {Command: "true"}}},
		"weak":  {Name: "weak", SandboxRef: "weak", Checks: map[string]repository.Check{"build": {Command: "true"}}}}}
	rec := &controller.CheckRunReconciler{Client: r.c, Scheme: r.c.Scheme(), Resolver: repos, SandboxProfiles: profiles, Executor: r.exec, Logs: store}
	ctx := context.Background()
	for _, repo := range []string{"plain", "weak"} {
		cr := &factoryv1.CheckRun{ObjectMeta: metav1.ObjectMeta{Name: "k2-cr-" + repo, Namespace: "default"}, Spec: factoryv1.CheckRunSpec{
			WorkItemRef: factoryv1.LocalRef{Name: "item-1"}, RepositoryRef: factoryv1.LocalRef{Name: repo}, Check: "build", Commit: r.commit}}
		if err := r.c.Create(ctx, cr); err != nil {
			t.Fatal(err)
		}
	}
	key := types.NamespacedName{Namespace: "default", Name: "k2-cr-plain"}
	_, _ = rec.Reconcile(ctx, ctrl.Request{NamespacedName: key})
	k1WaitPod(t, r.c, r.ns, "k2-cr-plain-check")
	k1PodPhase(t, r.c, r.ns, "k2-cr-plain-check", corev1.PodSucceeded, "", k1Exited(0), k1Exited(0))
	var cr factoryv1.CheckRun
	for i := 0; i < 50; i++ {
		_, _ = rec.Reconcile(ctx, ctrl.Request{NamespacedName: key})
		_ = r.c.Get(ctx, key, &cr)
		if cr.Status.Phase == factoryv1.CheckRunSucceeded {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if cr.Status.Isolation == nil || cr.Status.Isolation.Class != "gvisor" || cr.Status.Isolation.RuntimeClass != "gvisor" {
		t.Fatalf("check status.isolation = %+v (%s %s)", cr.Status.Isolation, cr.Status.Phase, cr.Status.Message)
	}
	weakKey := types.NamespacedName{Namespace: "default", Name: "k2-cr-weak"}
	_, _ = rec.Reconcile(ctx, ctrl.Request{NamespacedName: weakKey})
	_ = r.c.Get(ctx, weakKey, &cr)
	if cr.Status.Phase != factoryv1.CheckRunFailed || cr.Status.FailureClass != factoryv1.FailureClassInfrastructure ||
		!strings.Contains(cr.Status.Message, `isolation class "runc"`) {
		t.Fatalf("refused check: %s %s %q", cr.Status.Phase, cr.Status.FailureClass, cr.Status.Message)
	}
}

// AC-K2-5: a discussion pod runs under the profile's isolation (gvisor by default); a class the cluster cannot serve
// fails the discussion's session with the reason, and no pod is created.
func TestAC_K2_5_DiscussionPodIsolation(t *testing.T) {
	r := k1Discussions(t)
	resolver := k2RuntimeClasses(t, r.c)
	r.manager.Launcher.(*backend.KubernetesDiscussions).Site.Isolation = resolver
	ctx := context.Background()
	if _, err := r.manager.Open(ctx, r.spec("k2-disc")); err != nil {
		t.Fatal(err)
	}
	pod := k1WaitPod(t, r.c, r.ns, "k2-disc-discussion")
	if pod.Spec.RuntimeClassName == nil || *pod.Spec.RuntimeClassName != "gvisor" {
		t.Fatalf("discussion pod runtimeClassName = %v", pod.Spec.RuntimeClassName)
	}
	refused := r.spec("k2-disc-kata")
	refused.Profile = runtimepkg.SandboxProfile{Isolation: &runtimepkg.SandboxIsolation{Class: "kata", RuntimeClassName: "kata-qemu-absent"}}
	if _, err := r.manager.Open(ctx, refused); err != nil {
		t.Fatal(err)
	}
	st := k1WaitPhase(t, r.manager, discussion.Key{Namespace: "default", Name: "k2-disc-kata"}, discussion.Failed)
	if !strings.Contains(st.Message, `isolation class "kata" needs RuntimeClass "kata-qemu-absent"`) {
		t.Fatalf("refused discussion: %q", st.Message)
	}
	if !k1Gone(t, r.c, r.ns, "k2-disc-kata-discussion", &corev1.Pod{}) {
		t.Fatal("a refused discussion created a pod")
	}
	_ = r.manager.Close(ctx, discussion.Key{Namespace: "default", Name: "k2-disc"})
	time.Sleep(100 * time.Millisecond)
}

// AC-K2-6: bwrap records its isolation as class `bwrap`, so evidence stays comparable: a bwrap check's evidence states
// it and its result carries the class.
func TestAC_K2_6_BwrapRecordsItsClass(t *testing.T) {
	requireBwrap(t)
	root, commit := goModuleMirror(t)
	exec := goExecutor(t, root, t.TempDir())
	res, err := exec.Execute(context.Background(), checks.Request{Commit: commit, Command: "true"})
	if err != nil || res.IsolationClass != "bwrap" || !strings.Contains(res.Log, "=== sandbox isolation: bwrap ===") {
		t.Fatalf("bwrap check: %+v %v", res, err)
	}
}

// AC-K2-7: the console's read-only UI API exposes a run's effective isolation, for the run inspector.
func TestAC_K2_7_UIAPIExposesTheRunsIsolation(t *testing.T) {
	scheme := testScheme(t)
	run := &factoryv1.AgentRun{ObjectMeta: metav1.ObjectMeta{Name: "k2-ui-run", Namespace: "default",
		Labels: map[string]string{"factory.ai-dlc.io/work-item": "item-1"}},
		Spec:   factoryv1.AgentRunSpec{WorkItemRef: factoryv1.LocalRef{Name: "item-1"}, AgentRef: factoryv1.LocalRef{Name: "developer"}, Stage: "s", Step: "s"},
		Status: factoryv1.AgentRunStatus{Phase: factoryv1.RunSucceeded, Isolation: &factoryv1.IsolationStatus{Class: "gvisor", RuntimeClass: "gvisor"}}}
	c := testClient(t, scheme, planItem("item-1"), run)
	srv := httptest.NewServer(&ui.Handler{Client: c, Recorder: transcript.NewMemory(), Namespace: "default"})
	defer srv.Close()
	code, body := uiGet(t, srv.URL, "/api/v1/workitems/item-1")
	if code != http.StatusOK || !strings.Contains(string(body), `"isolation":{"class":"gvisor","runtimeClass":"gvisor"}`) {
		t.Fatalf("item detail %d: %.600s", code, body)
	}
}

// AC-K1-43 (the control-plane side): a canary probe exempted for the cluster (--network-canary-exempt, kind only) is
// passed to the pod and recorded wherever its isolation is: the pod's annotation, the AgentRun's and the CheckRun's
// status.isolation.canaryExempt and the check's evidence header.
func TestAC_K1_43_CanaryExemptionsAreRecorded(t *testing.T) {
	c := definitionClient(t)
	ns := k1RunNamespace(t, c)
	p := k1Provider(c, ns, &backend.RunFiles{Root: t.TempDir()}, &k1Logs{}, tokens.NewIssuer())
	p.Isolation = k2RuntimeClasses(t, c)
	p.CanaryExempt = []string{"apiserver"}
	ctx := context.Background()
	session, _ := p.Create(ctx, runtimepkg.SessionSpec{Namespace: "default", WorkItem: "item-1"})
	run, err := session.StartRun(ctx, k1Spec("k1-exempt", "k1-exempt-uid", "", ""), runtimepkg.Secrets{ToolToken: "t"})
	if err != nil {
		t.Fatal(err)
	}
	var pod corev1.Pod
	k1Get(t, c, ns, "k1-exempt-runner", &pod)
	env := map[string]string{}
	for _, e := range pod.Spec.InitContainers[0].Env {
		env[e.Name] = e.Value
	}
	if pod.Annotations[backend.AnnotationCanaryExempt] != "apiserver" || env["FACTORY_CANARY_EXEMPT"] != "apiserver" {
		t.Fatalf("pod annotation %q, init env %q", pod.Annotations[backend.AnnotationCanaryExempt], env["FACTORY_CANARY_EXEMPT"])
	}
	if got := run.(runtimepkg.CanaryExemptReporter).CanaryExempt(); len(got) != 1 || got[0] != "apiserver" {
		t.Fatalf("run reports %v", got)
	}
	r := &controller.AgentRunReconciler{Client: c, Scheme: c.Scheme(), Provider: p, Tokens: tokens.NewIssuer()}
	ar := &factoryv1.AgentRun{ObjectMeta: metav1.ObjectMeta{Name: "k1-exempt-ctrl", Namespace: "default"}, Spec: factoryv1.AgentRunSpec{
		WorkItemRef: factoryv1.LocalRef{Name: "item-1"}, AgentRef: factoryv1.LocalRef{Name: "developer"}, Stage: "s", Step: "s", MaxSteps: 5, TTLSeconds: 60}}
	if err := c.Create(ctx, ar); err != nil {
		t.Fatal(err)
	}
	key := types.NamespacedName{Namespace: "default", Name: "k1-exempt-ctrl"}
	for i := 0; i < 3; i++ {
		_, _ = r.Reconcile(ctx, ctrl.Request{NamespacedName: key})
	}
	_ = c.Get(ctx, key, ar)
	if ar.Status.Isolation == nil || len(ar.Status.Isolation.CanaryExempt) != 1 || ar.Status.Isolation.CanaryExempt[0] != "apiserver" {
		t.Fatalf("AgentRun status.isolation = %+v", ar.Status.Isolation)
	}

	rig := k1Checks(t)
	rig.exec.Site.Isolation = k2RuntimeClasses(t, rig.c)
	rig.exec.Site.CanaryExempt = []string{"apiserver"}
	rig.logs.set("k1-exempt-check-check", "ok\n", "")
	done := rig.start(ctx, checks.Request{Name: "k1-exempt-check", UID: "u", Namespace: "default", Commit: rig.commit, Command: "true"})
	k1WaitPod(t, rig.c, rig.ns, "k1-exempt-check-check")
	k1PodPhase(t, rig.c, rig.ns, "k1-exempt-check-check", corev1.PodSucceeded, "", k1Exited(0), k1Exited(0))
	out := k1Wait(t, done)
	if out.err != nil || len(out.res.CanaryExempt) != 1 ||
		!strings.Contains(out.res.Log, "=== sandbox isolation: gvisor (RuntimeClass gvisor); network canary exempt: apiserver ===") {
		t.Fatalf("check result %+v %v", out.res, out.err)
	}
}
