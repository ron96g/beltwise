package acceptance

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/backend"
	"github.com/ron96g/beltwise/controlplane/internal/checks"
	"github.com/ron96g/beltwise/controlplane/internal/controller"
	"github.com/ron96g/beltwise/controlplane/internal/repository"
	runtimepkg "github.com/ron96g/beltwise/controlplane/internal/runtime"
	"github.com/ron96g/beltwise/controlplane/internal/sandboxprofile"
	"github.com/ron96g/beltwise/controlplane/internal/services"
	"github.com/ron96g/beltwise/controlplane/internal/tokens"
	"github.com/ron96g/beltwise/controlplane/internal/transcript"
)

// k1CheckLogs is the kubelet's log endpoint for check pods (envtest runs no kubelet): the check container's output by
// pod; a stream from a later time (a reattach) sees only what was added after it.
type k1CheckLogs struct {
	mu   sync.Mutex
	logs map[string]string
	late map[string]string
}

func (l *k1CheckLogs) set(pod, out, late string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.logs == nil {
		l.logs, l.late = map[string]string{}, map[string]string{}
	}
	l.logs[pod], l.late[pod] = out, late
}

func (l *k1CheckLogs) Stream(_ context.Context, _, pod, _ string, since *time.Time) (io.ReadCloser, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if since != nil {
		return io.NopCloser(strings.NewReader(l.late[pod])), nil
	}
	return io.NopCloser(strings.NewReader(l.logs[pod])), nil
}

type k1CheckRig struct {
	c      client.Client
	ns     string
	commit string
	issuer tokens.Issuer
	files  *backend.RunFiles
	logs   *k1CheckLogs
	exec   *checks.KubernetesExecutor
}

// k1Checks sets up a run namespace, a factory mirror holding a candidate commit, and a kubernetes check executor.
func k1Checks(t *testing.T) *k1CheckRig {
	t.Helper()
	c := definitionClient(t)
	ns := k1RunNamespace(t, c)
	repo, _, candidate := candidateRepo(t)
	mirrors := t.TempDir()
	gitRun(t, mirrors, "clone", "-q", "--bare", repo, "item-mirror")
	rig := &k1CheckRig{c: c, ns: ns, commit: candidate, issuer: tokens.NewIssuer(), files: &backend.RunFiles{Root: t.TempDir()}, logs: &k1CheckLogs{}}
	site := k1Site(c, ns, rig.issuer)
	rig.exec = rig.executor(&site)
	rig.exec.MirrorRoot = mirrors
	return rig
}

func (r *k1CheckRig) executor(site *backend.PodSite) *checks.KubernetesExecutor {
	return &checks.KubernetesExecutor{Site: site, Files: r.files, Tokens: r.issuer, Logs: r.logs, PollInterval: 10 * time.Millisecond}
}

// k1PodPhase sets a check pod's phase and container states, as a kubelet would.
func k1PodPhase(t *testing.T, c client.Client, ns, name string, phase corev1.PodPhase, reason string, init, main *corev1.ContainerState) {
	t.Helper()
	var p corev1.Pod
	k1Get(t, c, ns, name, &p)
	p.Status.Phase, p.Status.Reason = phase, reason
	p.Status.InitContainerStatuses, p.Status.ContainerStatuses = nil, nil
	if init != nil {
		p.Status.InitContainerStatuses = []corev1.ContainerStatus{{Name: "workspace", Image: p.Spec.InitContainers[0].Image, State: *init}}
	}
	if main != nil {
		p.Status.ContainerStatuses = []corev1.ContainerStatus{{Name: "check", Image: p.Spec.Containers[0].Image, State: *main}}
	}
	if err := c.Status().Update(context.Background(), &p); err != nil {
		t.Fatal(err)
	}
}

func k1Exited(code int32) *corev1.ContainerState {
	return &corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: code}}
}

// k1WaitPod waits until the pod exists.
func k1WaitPod(t *testing.T, c client.Client, ns, name string) *corev1.Pod {
	t.Helper()
	for i := 0; i < 500; i++ {
		var p corev1.Pod
		if err := c.Get(context.Background(), types.NamespacedName{Namespace: ns, Name: name}, &p); err == nil {
			return &p
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("pod %s/%s never appeared", ns, name)
	return nil
}

type k1Exec struct {
	res checks.Result
	err error
}

func (r *k1CheckRig) start(ctx context.Context, req checks.Request) chan k1Exec {
	done := make(chan k1Exec, 1)
	go func() {
		res, err := r.exec.Execute(ctx, req)
		done <- k1Exec{res, err}
	}()
	return done
}

func k1Wait(t *testing.T, done chan k1Exec) k1Exec {
	t.Helper()
	select {
	case out := <-done:
		return out
	case <-time.After(20 * time.Second):
		t.Fatal("the check never finished")
	}
	return k1Exec{}
}

type k1SafeBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (s *k1SafeBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *k1SafeBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// AC-K1-21: a CheckRun on the kubernetes backend runs as one hardened Pod (`<check>-check`) in the run namespace,
// labelled with the check, with a check-scoped token Secret; only the init container gets the token and fetches the
// candidate commit's workspace bundle over the runtime listener (the mirror is never mounted); the check container
// runs in the profile's image on a writable emptyDir checkout, HOME/TMPDIR on a tmpfs, with the profile env, the scope
// env and each cache as an emptyDir — and no token.
func TestAC_K1_21_CheckPodPerCheckRun(t *testing.T) {
	r := k1Checks(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	profile := backend.Profile{Name: "go-build", Image: "golang:1.26", Env: map[string]string{"GOFLAGS": "-mod=mod"},
		Caches: []backend.Cache{{Name: "go-build", Env: "GOCACHE"}}}
	env := map[string]string{"GOFLAGS": "-mod=mod", "FACTORY_SCOPE": "changed", "FACTORY_MODULES": "api"}
	done := r.start(ctx, checks.Request{Name: "cr-1", UID: "uid-1", Commit: r.commit, Command: "make test", Env: env,
		Profile: func() backend.Profile { p := profile; p.Env = env; return p }()})
	pod := k1WaitPod(t, r.c, r.ns, "cr-1-check")

	if pod.Labels[checks.LabelCheck] != "cr-1" || pod.Labels[checks.LabelCheckUID] != "uid-1" {
		t.Fatalf("labels = %v", pod.Labels)
	}
	s := pod.Spec
	if s.AutomountServiceAccountToken == nil || *s.AutomountServiceAccountToken || s.ServiceAccountName != "factory-runner" ||
		s.RestartPolicy != corev1.RestartPolicyNever {
		t.Fatal("the check pod is not hardened like a runner pod")
	}
	for _, ctr := range append(append([]corev1.Container{}, s.InitContainers...), s.Containers...) {
		sc := ctr.SecurityContext
		if sc == nil || !*sc.ReadOnlyRootFilesystem || *sc.AllowPrivilegeEscalation || sc.Capabilities.Drop[0] != "ALL" {
			t.Fatalf("container %s is not hardened", ctr.Name)
		}
	}
	main := s.Containers[0]
	if main.Image != "golang:1.26" || !strings.HasSuffix(main.Command[2], "make test") {
		t.Fatalf("check container = %s %v", main.Image, main.Command)
	}
	cenv := map[string]string{}
	for _, e := range main.Env {
		if e.ValueFrom != nil || strings.HasPrefix(e.Name, "FACTORY_TOKEN") || strings.HasPrefix(e.Name, "FACTORY_RUNTIME") {
			t.Fatalf("the check container gets %s", e.Name)
		}
		cenv[e.Name] = e.Value
	}
	if cenv["HOME"] != "/tmp" || cenv["TMPDIR"] != "/tmp" || cenv["GOFLAGS"] != "-mod=mod" || cenv["FACTORY_SCOPE"] != "changed" ||
		cenv["FACTORY_MODULES"] != "api" || cenv["GOCACHE"] != "/cache/go-build" {
		t.Fatalf("check env = %v", cenv)
	}
	volumes := map[string]corev1.Volume{}
	for _, v := range s.Volumes {
		if v.HostPath != nil || v.PersistentVolumeClaim != nil {
			t.Fatalf("volume %s mounts host or shared storage", v.Name)
		}
		volumes[v.Name] = v
	}
	if volumes["candidate"].EmptyDir == nil || volumes["tmp"].EmptyDir == nil || volumes["tmp"].EmptyDir.Medium != corev1.StorageMediumMemory ||
		volumes["cache-go-build"].EmptyDir == nil {
		t.Fatalf("volumes = %v", s.Volumes)
	}
	for _, e := range s.InitContainers[0].Env {
		if e.Name == "FACTORY_TOKEN" && (e.ValueFrom == nil || e.ValueFrom.SecretKeyRef.Name != "cr-1-check-token") {
			t.Fatal("the init container's token does not come from the check's token Secret")
		}
	}
	var secret corev1.Secret
	k1Get(t, r.c, r.ns, "cr-1-check-token", &secret)
	token := string(secret.Data["token"])
	if subject, ok := r.issuer.Verify(token); !ok || subject != checks.CheckSubject("cr-1") {
		t.Fatalf("check token subject = %q %v", subject, ok)
	}

	// The token fetches exactly the candidate commit over the runtime listener, and nothing a run can upload.
	mux := services.NewMux(services.Handlers{Workspace: &services.WorkspaceHandler{Verifier: r.issuer, Bundles: services.BundleChain{&backend.RunFiles{Root: t.TempDir()}, r.files}},
		Audiences: r.issuer.(tokens.AudienceVerifier)})
	url, _ := k1Serve(t, services.RuntimeListener{Insecure: true}, mux, nil)
	code, bundle := k1Do(t, http.MethodGet, url+services.WorkspacePath, token, nil)
	if code != http.StatusOK {
		t.Fatalf("check bundle: %d", code)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "b"), bundle, 0o600); err != nil {
		t.Fatal(err)
	}
	gitRun(t, dir, "clone", "-q", filepath.Join(dir, "b"), "c")
	if got := trim(gitRun(t, filepath.Join(dir, "c"), "rev-parse", "HEAD")); got != r.commit {
		t.Fatalf("check bundle HEAD = %s, want the candidate %s", got, r.commit)
	}
	runs := k1Listener(t, r.issuer, &backend.RunFiles{Root: t.TempDir()}, 1<<20)
	for _, path := range []string{services.ExportPath, services.EventsPath, services.ResultPath} {
		if code, _ := k1Do(t, http.MethodPost, runs+path, token, []byte(`{"export":"none","result":{}}`)); code != http.StatusForbidden {
			t.Fatalf("a check token uploads to %s: %d, want 403", path, code)
		}
	}
	cancel()
	k1Wait(t, done)
}

// AC-K1-22: the check's verdict comes from the check container's exit code, its output streams into the live log while
// it runs, and the evidence starts with the effective sandbox (backend kubernetes, network none, caches as emptyDir);
// afterwards the pod and its token Secret are gone and the token is revoked.
func TestAC_K1_22_CheckVerdictLiveLogAndEvidence(t *testing.T) {
	r := k1Checks(t)
	for _, tc := range []struct {
		name   string
		code   int32
		passed bool
	}{{"cr-pass", 0, true}, {"cr-fail", 3, false}} {
		live := &k1SafeBuffer{}
		r.logs.set(tc.name+"-check", "compiling\nok\n", "")
		done := r.start(context.Background(), checks.Request{Name: tc.name, UID: "uid-" + tc.name, Commit: r.commit, Command: "make test",
			Profile: backend.Profile{Name: "go", Caches: []backend.Cache{{Name: "go-build", Env: "GOCACHE"}}}, Live: live})
		k1WaitPod(t, r.c, r.ns, tc.name+"-check")
		var secret corev1.Secret
		k1Get(t, r.c, r.ns, tc.name+"-check-token", &secret)
		k1PodPhase(t, r.c, r.ns, tc.name+"-check", corev1.PodRunning, "", k1Exited(0), &corev1.ContainerState{Running: &corev1.ContainerStateRunning{}})
		time.Sleep(50 * time.Millisecond)
		if !strings.Contains(live.String(), "compiling") {
			t.Fatalf("%s: the running check's output is not in the live log: %q", tc.name, live.String())
		}
		// The fetch succeeded: the single-use check token is spent while the check still runs.
		if _, ok := r.issuer.Verify(string(secret.Data["token"])); ok {
			t.Fatalf("%s: the check token outlived its fetch", tc.name)
		}
		if !k1Gone(t, r.c, r.ns, tc.name+"-check-token", &corev1.Secret{}) {
			t.Fatalf("%s: the check token Secret outlived its fetch", tc.name)
		}
		k1PodPhase(t, r.c, r.ns, tc.name+"-check", corev1.PodSucceeded, "", k1Exited(0), k1Exited(tc.code))
		out := k1Wait(t, done)
		if out.err != nil || out.res.Passed != tc.passed || out.res.ExitCode != int(tc.code) {
			t.Fatalf("%s: result %+v err %v", tc.name, out.res, out.err)
		}
		if !strings.HasPrefix(out.res.Log, "=== sandbox: backend=kubernetes; network=none; caches=go-build→GOCACHE (emptyDir") ||
			!strings.Contains(out.res.Log, "compiling") {
			t.Fatalf("%s: evidence = %q", tc.name, out.res.Log)
		}
		if !k1Gone(t, r.c, r.ns, tc.name+"-check", &corev1.Pod{}) || !k1Gone(t, r.c, r.ns, tc.name+"-check-token", &corev1.Secret{}) {
			t.Fatalf("%s: the check pod or its token Secret outlived the check", tc.name)
		}
		if _, ok := r.issuer.Verify(string(secret.Data["token"])); ok {
			t.Fatalf("%s: the check token outlived the check", tc.name)
		}
	}
}

// AC-K1-23: the kubernetes backend honours only network `none` on check pods: a profile asking for allowlist or open
// network is refused with a readable reason (no pod is created, never a silently granted network); a profile's declared
// tools come from its image (no installer, no toolchain mount, the image's PATH, `tools=image` in the evidence), and a
// profile without an image of its own has them reported not provisioned with the reason (ADR-0199).
func TestAC_K1_23_CheckProfileNetworkAndToolsOnPods(t *testing.T) {
	r := k1Checks(t)
	for _, mode := range []string{"allowlist", "open"} {
		_, err := r.exec.Execute(context.Background(), checks.Request{Name: "cr-net-" + mode, UID: "u", Commit: r.commit, Command: "true",
			Profile: backend.Profile{Name: "net", NetworkMode: mode, AcceptWeakerIsolation: true}})
		if err == nil || !strings.Contains(err.Error(), "grants only network none") {
			t.Fatalf("network %s: err = %v", mode, err)
		}
		if !k1Gone(t, r.c, r.ns, "cr-net-"+mode+"-check", &corev1.Pod{}) {
			t.Fatalf("network %s: a pod was created", mode)
		}
	}
	// Tools come from the profile's image (ADR-0199): no installer runs and nothing is reported missing.
	r.logs.set("cr-img-check", "codespell ok\n", "")
	done := r.start(context.Background(), checks.Request{Name: "cr-img", UID: "u", Commit: r.commit, Command: "codespell",
		Profile: backend.Profile{Name: "lint", Image: "ghcr.io/acme/lint:1", Tools: []backend.Tool{{Name: "codespell", Provides: "bin/codespell", Type: "command"}}}})
	pod := k1WaitPod(t, r.c, r.ns, "cr-img-check")
	if pod.Spec.Containers[0].Image != "ghcr.io/acme/lint:1" {
		t.Fatalf("check image = %s", pod.Spec.Containers[0].Image)
	}
	for _, e := range pod.Spec.Containers[0].Env {
		if e.Name == "PATH" {
			t.Fatal("the check container's PATH is not the image's")
		}
	}
	for _, m := range pod.Spec.Containers[0].VolumeMounts {
		if m.MountPath == backend.ToolsMount {
			t.Fatal("the check container mounts the factory toolchain cache")
		}
	}
	k1PodPhase(t, r.c, r.ns, "cr-img-check", corev1.PodSucceeded, "", k1Exited(0), k1Exited(0))
	out := k1Wait(t, done)
	if out.err != nil || !out.res.Passed || out.res.ToolFailure != "" || !strings.Contains(out.res.Log, "toolchain: tools=image") {
		t.Fatalf("tools from the image: %+v %v", out.res, out.err)
	}

	// A profile without its own image runs in the runner image, which carries none of its tools: said so.
	r.logs.set("cr-tools-check", "codespell: not found\n", "")
	done = r.start(context.Background(), checks.Request{Name: "cr-tools", UID: "u", Commit: r.commit, Command: "codespell",
		Profile: backend.Profile{Name: "lint", Tools: []backend.Tool{{Name: "codespell", Provides: "bin/codespell", Type: "command"}}}})
	k1WaitPod(t, r.c, r.ns, "cr-tools-check")
	k1PodPhase(t, r.c, r.ns, "cr-tools-check", corev1.PodFailed, "", k1Exited(0), k1Exited(127))
	out = k1Wait(t, done)
	if out.err != nil || out.res.Passed || !strings.Contains(out.res.ToolFailure, "declare an image that contains the tools") ||
		!strings.Contains(out.res.Log, "toolchain: FAILED codespell") {
		t.Fatalf("tools without an image: %+v %v", out.res, out.err)
	}
}

// AC-K1-24: a check pod never stalls: a failed workspace fetch, an image that cannot be pulled, a pod that ended
// without an exit code, one that disappeared and one that never started are each an error (the CheckRun's
// infrastructure failure), and the pod is cleaned up; a pod past its deadline is a timed-out check (exit -1).
func TestAC_K1_24_CheckPodsNeverStall(t *testing.T) {
	r := k1Checks(t)
	r.exec.StartTimeout = 2 * time.Second
	cases := []struct {
		name  string
		drive func(pod string)
		want  string
	}{
		{"cr-fetch", func(pod string) {
			k1PodPhase(t, r.c, r.ns, pod, corev1.PodFailed, "", &corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 1, Reason: "Error"}}, nil)
		}, "could not fetch the candidate commit"},
		{"cr-pull", func(pod string) {
			k1PodPhase(t, r.c, r.ns, pod, corev1.PodPending, "", k1Exited(0), &corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ImagePullBackOff", Message: "no such image"}})
		}, "ImagePullBackOff"},
		{"cr-noexit", func(pod string) {
			k1PodPhase(t, r.c, r.ns, pod, corev1.PodFailed, "Evicted", k1Exited(0), nil)
		}, "without an exit code"},
		{"cr-gone", func(pod string) {
			if err := r.c.Delete(context.Background(), &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: pod, Namespace: r.ns}}, client.GracePeriodSeconds(0)); err != nil {
				t.Fatal(err)
			}
		}, "disappeared"},
		{"cr-pending", func(string) {}, "did not start within"},
	}
	for _, tc := range cases {
		done := r.start(context.Background(), checks.Request{Name: tc.name, UID: "u", Commit: r.commit, Command: "true"})
		k1WaitPod(t, r.c, r.ns, tc.name+"-check")
		tc.drive(tc.name + "-check")
		out := k1Wait(t, done)
		if out.err == nil || !strings.Contains(out.err.Error(), tc.want) || errorsIsTransient(out.err) {
			t.Fatalf("%s: err = %v, want a permanent %q", tc.name, out.err, tc.want)
		}
		if !k1Gone(t, r.c, r.ns, tc.name+"-check", &corev1.Pod{}) {
			t.Fatalf("%s: the pod was not cleaned up", tc.name)
		}
	}
	done := r.start(context.Background(), checks.Request{Name: "cr-slow", UID: "u", Commit: r.commit, Command: "sleep 999", TimeoutSeconds: 5})
	pod := k1WaitPod(t, r.c, r.ns, "cr-slow-check")
	if pod.Spec.ActiveDeadlineSeconds == nil || *pod.Spec.ActiveDeadlineSeconds < 5 {
		t.Fatal("the check pod is not bounded by the check's timeout")
	}
	k1PodPhase(t, r.c, r.ns, "cr-slow-check", corev1.PodFailed, "DeadlineExceeded", k1Exited(0), nil)
	out := k1Wait(t, done)
	if out.err != nil || out.res.Passed || out.res.ExitCode != -1 || !strings.Contains(out.res.Log, "timed out") {
		t.Fatalf("deadline: %+v %v", out.res, out.err)
	}
}

func errorsIsTransient(err error) bool {
	return err != nil && strings.Contains(err.Error(), runtimepkg.ErrTransient.Error())
}

// AC-K1-25: a restarted manager (a new executor, a new in-memory issuer) reattaches to a running check pod by its
// deterministic name: no second pod, the check token re-adopted for its remaining lifetime, the live log resumed, and
// the evidence read in full from the pod once it ends.
func TestAC_K1_25_CheckReattachesAfterRestart(t *testing.T) {
	r := k1Checks(t)
	ctx, stop := context.WithCancel(context.Background())
	done := r.start(ctx, checks.Request{Name: "cr-r", UID: "uid-r", Commit: r.commit, Command: "make"})
	first := k1WaitPod(t, r.c, r.ns, "cr-r-check")
	var secret corev1.Secret
	k1Get(t, r.c, r.ns, "cr-r-check-token", &secret)
	stop() // the manager goes away mid-check
	if out := k1Wait(t, done); !errorsIsTransient(out.err) {
		t.Fatalf("an interrupted check: %v, want a transient error", out.err)
	}

	after := tokens.NewIssuer()
	site := k1Site(r.c, r.ns, after)
	r.issuer = after
	r.exec = r.executor(&site)
	r.logs.set("cr-r-check", "before the restart\nafter the restart\n", "after the restart\n")
	live := &k1SafeBuffer{}
	done = r.start(context.Background(), checks.Request{Name: "cr-r", UID: "uid-r", Commit: r.commit, Command: "make", Live: live})
	time.Sleep(50 * time.Millisecond)
	if subject, audience, ok := after.(tokens.AudienceVerifier).VerifyAudience(string(secret.Data["token"])); !ok ||
		subject != checks.CheckSubject("cr-r") || audience != tokens.AudienceCheck {
		t.Fatalf("the reattached check's token: %q %q %v, want re-adopted as a check token", subject, audience, ok)
	}
	var again corev1.Pod
	k1Get(t, r.c, r.ns, "cr-r-check", &again)
	if again.UID != first.UID {
		t.Fatal("the restart created a second check pod")
	}
	k1PodPhase(t, r.c, r.ns, "cr-r-check", corev1.PodSucceeded, "", k1Exited(0), k1Exited(0))
	out := k1Wait(t, done)
	if out.err != nil || !out.res.Passed || !strings.Contains(out.res.Log, "before the restart") {
		t.Fatalf("reattached: %+v %v", out.res, out.err)
	}
	if l := live.String(); !strings.Contains(l, "restarted") || strings.Contains(l, "before the restart") {
		t.Fatalf("live log after the restart = %q", l)
	}
}

// AC-K1-26: through the CheckRun controller, a check on the kubernetes backend is polled and requeued (never holding a
// reconcile worker for the whole check), gets the cleanup finalizer, records the
// verdict and the evidence from its pod and its output in the live log store (CheckLogKey); a profile asking for
// network fails the CheckRun as an infrastructure failure with the reason; deleting the CheckRun removes its pod
// before the finalizer is released.
func TestAC_K1_26_CheckRunLifecycleOnKubernetes(t *testing.T) {
	r := k1Checks(t)
	store := transcript.NewMemory()
	repos := &repository.MemoryResolver{Repos: map[string]repository.Repository{"repo-a": {Name: "repo-a", SandboxRef: "go", Checks: map[string]repository.Check{
		"build": {Command: "make build"}}}}}
	profiles := &sandboxprofile.MemoryResolver{Profiles: map[string]sandboxprofile.SandboxProfile{"go": {Name: "go"}}}
	rec := &controller.CheckRunReconciler{Client: r.c, Scheme: r.c.Scheme(), Resolver: repos, SandboxProfiles: profiles, Executor: r.exec, Logs: store}
	ctx := context.Background()
	mk := func(name string) types.NamespacedName {
		cr := &factoryv1.CheckRun{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"}, Spec: factoryv1.CheckRunSpec{
			WorkItemRef: factoryv1.LocalRef{Name: "item-1"}, RepositoryRef: factoryv1.LocalRef{Name: "repo-a"}, Check: "build", Commit: r.commit}}
		if err := r.c.Create(ctx, cr); err != nil {
			t.Fatal(err)
		}
		return types.NamespacedName{Namespace: "default", Name: name}
	}
	get := func(key types.NamespacedName) *factoryv1.CheckRun {
		var cr factoryv1.CheckRun
		if err := r.c.Get(ctx, key, &cr); err != nil {
			t.Fatal(err)
		}
		return &cr
	}

	key := mk("k1-check-ok")
	r.logs.set("k1-check-ok-check", "built\n", "")
	// A pod-backed check never holds the reconcile worker: each reconcile observes and requeues.
	res, err := rec.Reconcile(ctx, ctrl.Request{NamespacedName: key})
	if err != nil || res.RequeueAfter == 0 {
		t.Fatalf("first reconcile: %+v %v, want a requeue", res, err)
	}
	k1WaitPod(t, r.c, r.ns, "k1-check-ok-check")
	if cr := get(key); len(cr.Finalizers) == 0 || cr.Status.Phase != factoryv1.CheckRunRunning {
		t.Fatalf("the running CheckRun: phase %s finalizers %v", cr.Status.Phase, cr.Finalizers)
	}
	k1PodPhase(t, r.c, r.ns, "k1-check-ok-check", corev1.PodRunning, "", k1Exited(0), &corev1.ContainerState{Running: &corev1.ContainerStateRunning{}})
	if res, err := rec.Reconcile(ctx, ctrl.Request{NamespacedName: key}); err != nil || res.RequeueAfter == 0 {
		t.Fatalf("running reconcile: %+v %v", res, err)
	}
	k1PodPhase(t, r.c, r.ns, "k1-check-ok-check", corev1.PodSucceeded, "", k1Exited(0), k1Exited(0))
	if _, err := rec.Reconcile(ctx, ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatal(err)
	}
	cr := get(key)
	if cr.Status.Phase != factoryv1.CheckRunSucceeded || cr.Status.Evidence == nil ||
		!strings.Contains(cr.Status.Evidence.Log, "backend=kubernetes") || !strings.Contains(cr.Status.Evidence.Log, "built") {
		t.Fatalf("checkrun = %s %+v", cr.Status.Phase, cr.Status.Evidence)
	}
	entries, _ := store.Entries(ctx, transcript.CheckLogKey("k1-check-ok"))
	var logged string
	for _, e := range entries {
		logged += e.Content
	}
	if !strings.Contains(logged, "built") || !strings.Contains(logged, "backend=kubernetes") {
		t.Fatalf("live log = %q", logged)
	}
	if err := r.c.Delete(ctx, cr); err != nil {
		t.Fatal(err)
	}
	if _, err := rec.Reconcile(ctx, ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatal(err)
	}
	if err := r.c.Get(ctx, key, &factoryv1.CheckRun{}); err == nil {
		t.Fatal("the deleted CheckRun was not released")
	}

	profiles.Profiles["go"] = sandboxprofile.SandboxProfile{Name: "go", Network: sandboxprofile.Network{Mode: "allowlist"}, AcceptWeakerIsolation: true}
	net := mk("k1-check-net")
	if _, err := rec.Reconcile(ctx, ctrl.Request{NamespacedName: net}); err != nil {
		t.Fatal(err)
	}
	cr = get(net)
	if cr.Status.Phase != factoryv1.CheckRunFailed || cr.Status.FailureClass != factoryv1.FailureClassInfrastructure ||
		!strings.Contains(cr.Status.Message, "grants only network none") {
		t.Fatalf("network profile: %s %s %q", cr.Status.Phase, cr.Status.FailureClass, cr.Status.Message)
	}
}

// AC-K1-27: tokens carry an audience and the runtime routes authorize by the route matrix: run tokens reach the
// run's routes; a check token only /workspace/bundle (403 on the model proxy, /mcp and every run-only route), where a
// successful fetch spends it (a second fetch is 410 Gone); chat and explanation tokens only the model proxy; a discussion
// token the proxy, /mcp, its bundle and the turn routes; a token without an audience nothing (fails closed); an
// unknown token 401.
func TestAC_K1_27_TokenAudiencesGuardTheRoutes(t *testing.T) {
	issuer := tokens.NewIssuer()
	files := &backend.RunFiles{Root: t.TempDir()}
	repo, base, _ := candidateRepo(t)
	if _, _, err := files.Prepare(context.Background(), checks.CheckSubject("cr-a"), "u", []runtimepkg.Seed{{Repository: "r", Commit: base, Path: repo}}); err != nil {
		t.Fatal(err)
	}
	audiences := issuer.(tokens.AudienceVerifier)
	mux := services.NewMux(services.Handlers{ModelProxy: k1Marker("proxy"), MCP: k1Marker("mcp"), Outputs: k1Marker("outputs"),
		Export: k1Marker("export"), Events: k1Marker("events"), Result: k1Marker("result"),
		DiscussionTurns: k1Marker("turns"), DiscussionEvents: k1Marker("discussion-events"),
		Workspace: &services.WorkspaceHandler{Verifier: issuer, Bundles: files, Audiences: audiences},
		Audiences: audiences})
	url, _ := k1Serve(t, services.RuntimeListener{Insecure: true}, mux, nil)
	runTok, _ := issuer.Issue("run-a", tokens.Grant{Audience: tokens.AudienceRun})
	checkTok, _ := issuer.Issue(checks.CheckSubject("cr-a"), tokens.Grant{Audience: tokens.AudienceCheck})

	proxy := []string{"/v1/chat/completions", "/chat/completions"}
	runOnly := []string{tools0OutputsPath, services.ExportPath, services.EventsPath, services.ResultPath}
	turns := []string{services.DiscussionTurnsPath, services.DiscussionEventsPath}
	allowed := map[tokens.Audience][]string{
		tokens.AudienceRun:        append(append(append([]string{}, proxy...), "/mcp"), runOnly...),
		tokens.AudienceCheck:      nil,
		tokens.AudienceChat:       proxy,
		tokens.AudienceExplain:    proxy,
		tokens.AudienceDiscussion: append(append(append([]string{}, proxy...), "/mcp"), turns...),
		"":                        nil,
	}
	for audience, routes := range allowed {
		tok, _ := issuer.Issue("subject-"+string(audience), tokens.Grant{Audience: audience})
		ok := map[string]bool{}
		for _, r := range routes {
			ok[r] = true
		}
		for _, path := range services.Routes {
			if path == services.WorkspacePath {
				continue
			}
			want := http.StatusForbidden
			if ok[path] {
				want = http.StatusOK
			}
			if code, _ := k1Do(t, http.MethodPost, url+path, tok, []byte("{}")); code != want {
				t.Errorf("%q token on %s: %d, want %d", audience, path, code, want)
			}
		}
	}
	for _, path := range services.Routes {
		if code, _ := k1Do(t, http.MethodPost, url+path, "forged", []byte("{}")); code != http.StatusUnauthorized {
			t.Errorf("unknown token on %s: %d, want 401", path, code)
		}
	}
	for _, path := range append(append([]string{"/mcp"}, proxy...), runOnly...) {
		if code, _ := k1Do(t, http.MethodPost, url+path, checkTok, []byte("{}")); code != http.StatusForbidden {
			t.Errorf("check token on %s: %d, want 403", path, code)
		}
	}
	if code, body := k1Do(t, http.MethodGet, url+services.WorkspacePath, checkTok, nil); code != http.StatusOK || len(body) == 0 {
		t.Fatalf("check token fetching its bundle: %d", code)
	}
	// A spent single-use token is told so (410): the pod stops at once instead of retrying (ADR-0187 Q14).
	if code, _ := k1Do(t, http.MethodGet, url+services.WorkspacePath, checkTok, nil); code != http.StatusGone {
		t.Fatalf("a spent check token fetches again: %d, want 410", code)
	}
	if _, ok := issuer.Verify(runTok); !ok {
		t.Fatal("spending a check token revoked a run token")
	}
}

// k1FailingReclaim is a check executor whose pods cannot be removed yet.
type k1FailingReclaim struct{ checks.FakeExecutor }

func (*k1FailingReclaim) ReclaimCheck(context.Context, string) error {
	return io.ErrUnexpectedEOF
}

// AC-K1-28: a CheckRun whose check pod cannot be reclaimed yet keeps its finalizer, backs off and records a Warning
// event (ReclaimFailed), like a run's PollFailed.
func TestAC_K1_28_ReclaimFailureIsAWarning(t *testing.T) {
	c := definitionClient(t)
	events := record.NewFakeRecorder(8)
	rec := &controller.CheckRunReconciler{Client: c, Scheme: c.Scheme(), Events: events,
		Executor: &k1FailingReclaim{checks.FakeExecutor{Result: &checks.Result{Passed: true}}},
		Resolver: &repository.MemoryResolver{Repos: map[string]repository.Repository{"repo-a": {Name: "repo-a", Checks: map[string]repository.Check{"build": {Command: "true"}}}}}}
	ctx := context.Background()
	cr := &factoryv1.CheckRun{ObjectMeta: metav1.ObjectMeta{Name: "k1-reclaim", Namespace: "default"}, Spec: factoryv1.CheckRunSpec{
		WorkItemRef: factoryv1.LocalRef{Name: "item-1"}, RepositoryRef: factoryv1.LocalRef{Name: "repo-a"}, Check: "build", Commit: "abc"}}
	if err := c.Create(ctx, cr); err != nil {
		t.Fatal(err)
	}
	key := types.NamespacedName{Namespace: "default", Name: "k1-reclaim"}
	if _, err := rec.Reconcile(ctx, ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatal(err)
	}
	if err := c.Get(ctx, key, cr); err != nil || len(cr.Finalizers) == 0 {
		t.Fatalf("finalizers = %v (%v)", cr.Finalizers, err)
	}
	if err := c.Delete(ctx, cr); err != nil {
		t.Fatal(err)
	}
	if _, err := rec.Reconcile(ctx, ctrl.Request{NamespacedName: key}); err == nil {
		t.Fatal("a failing reclaim did not back off")
	}
	select {
	case e := <-events.Events:
		if !strings.Contains(e, "ReclaimFailed") {
			t.Fatalf("event = %q", e)
		}
	default:
		t.Fatal("no Warning for the failing reclaim")
	}
	if err := c.Get(ctx, key, cr); err != nil || len(cr.Finalizers) == 0 {
		t.Fatal("the CheckRun was released before its pod was reclaimed")
	}
	cr.Finalizers = nil
	_ = c.Update(ctx, cr)
}
