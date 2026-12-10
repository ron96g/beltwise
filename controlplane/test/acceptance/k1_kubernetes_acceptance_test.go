package acceptance

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/backend"
	"github.com/ron96g/beltwise/controlplane/internal/controller"
	"github.com/ron96g/beltwise/controlplane/internal/ingest"
	runtimepkg "github.com/ron96g/beltwise/controlplane/internal/runtime"
	"github.com/ron96g/beltwise/controlplane/internal/services"
	"github.com/ron96g/beltwise/controlplane/internal/tokens"
	"github.com/ron96g/beltwise/controlplane/internal/transcript"
	"github.com/ron96g/beltwise/controlplane/internal/ui"
)

// k1Logs is the test double for the kubelet's log endpoint (envtest runs no kubelet): a runner's log tail by pod name —
// diagnostics only.
type k1Logs struct {
	mu   sync.Mutex
	logs map[string]string
}

func (l *k1Logs) set(pod, log string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.logs == nil {
		l.logs = map[string]string{}
	}
	l.logs[pod] = log
}

func (l *k1Logs) Tail(_ context.Context, _, pod, _ string, _ int64) ([]byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return []byte(l.logs[pod]), nil
}

var k1NamespaceSeq atomic.Int32

// k1RunNamespace creates a fresh run namespace on the envtest API server.
func k1RunNamespace(t *testing.T, c client.Client) string {
	t.Helper()
	name := fmt.Sprintf("factory-runs-%d", k1NamespaceSeq.Add(1))
	if err := c.Create(context.Background(), &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: name}}); err != nil {
		t.Fatal(err)
	}
	return name
}

func k1Provider(c client.Client, ns string, files *backend.RunFiles, logs backend.PodLogs, issuer tokens.Issuer) *backend.KubernetesProvider {
	return &backend.KubernetesProvider{PodSite: k1Site(c, ns, issuer), Logs: logs, Files: files}
}

// k1Site is the shared pod site runner and check pods are created with.
func k1Site(c client.Client, ns string, issuer tokens.Issuer) backend.PodSite {
	return backend.PodSite{Client: c, Tokens: issuer.(tokens.Adopter), Namespace: ns,
		Image: "factory/dataplane@sha256:0123", RuntimeURL: "https://factory-runtime.factory-system.svc:8443",
		CASecret: "factory-runtime-ca", ServiceAccount: "factory-runner"}
}

func k1Spec(run, uid, repo, commit string) runtimepkg.RunSpec {
	spec := runtimepkg.RunSpec{Protocol: runtimepkg.Protocol, Namespace: "default", Run: run, RunUID: uid,
		Task: runtimepkg.Task{User: "do it"}, MaxSteps: 10, TTLSeconds: 600, Model: runtimepkg.ModelEndpoint{Name: "tier:coding"},
		Agent: runtimepkg.Agent{ID: "developer", System: "you develop"}}
	if repo != "" {
		spec.Seeds = []runtimepkg.Seed{{Repository: "app", Commit: commit, Path: repo}}
	}
	return spec
}

func k1Start(t *testing.T, p *backend.KubernetesProvider, spec runtimepkg.RunSpec, token string) runtimepkg.Run {
	t.Helper()
	session, err := p.Create(context.Background(), runtimepkg.SessionSpec{Namespace: "default", WorkItem: "item-1"})
	if err != nil {
		t.Fatal(err)
	}
	run, err := session.StartRun(context.Background(), spec, runtimepkg.Secrets{ModelToken: token, ToolToken: token})
	if err != nil {
		t.Fatalf("start run: %v", err)
	}
	return run
}

func k1Get(t *testing.T, c client.Client, ns, name string, obj client.Object) {
	t.Helper()
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: ns, Name: name}, obj); err != nil {
		t.Fatalf("get %s/%s: %v", ns, name, err)
	}
}

func k1Gone(t *testing.T, c client.Client, ns, name string, obj client.Object) bool {
	t.Helper()
	err := c.Get(context.Background(), types.NamespacedName{Namespace: ns, Name: name}, obj)
	if err != nil && !apierrors.IsNotFound(err) {
		t.Fatal(err)
	}
	return apierrors.IsNotFound(err)
}

func k1SetPhase(t *testing.T, c client.Client, ns, pod string, phase corev1.PodPhase) {
	t.Helper()
	var p corev1.Pod
	k1Get(t, c, ns, pod, &p)
	p.Status.Phase = phase
	if err := c.Status().Update(context.Background(), &p); err != nil {
		t.Fatal(err)
	}
}

// AC-K1-5: starting a run on the kubernetes backend creates, in the run namespace, a token Secret, a job ConfigMap and
// one runner Pod with deterministic names (`<run>-runner-token`, `<run>-runner-job`, `<run>-runner`), labelled with
// the run, its UID, the item and the AgentRun's namespace; the job pieces ride in the ConfigMap, the token only in the
// Secret; starting again is idempotent.
func TestAC_K1_5_RunnerPodPerRun(t *testing.T) {
	c := definitionClient(t)
	ns := k1RunNamespace(t, c)
	repo, base, _ := candidateRepo(t)
	issuer := tokens.NewIssuer()
	token, _ := issuer.Issue("run-a", tokens.Grant{Audience: tokens.AudienceRun})
	p := k1Provider(c, ns, &backend.RunFiles{Root: t.TempDir()}, &k1Logs{}, issuer)
	spec := k1Spec("run-a", "uid-a", repo, base)
	k1Start(t, p, spec, token)
	k1Start(t, p, spec, token)

	var pods corev1.PodList
	if err := c.List(context.Background(), &pods, client.InNamespace(ns)); err != nil {
		t.Fatal(err)
	}
	if len(pods.Items) != 1 || pods.Items[0].Name != "run-a-runner" {
		t.Fatalf("pods = %d, want exactly run-a-runner", len(pods.Items))
	}
	pod := pods.Items[0]
	for k, want := range map[string]string{backend.LabelRun: "run-a", backend.LabelRunUID: "uid-a", backend.LabelWorkItem: "item-1",
		backend.LabelNamespace: "default", backend.LabelManagedBy: "software-factory"} {
		if pod.Labels[k] != want {
			t.Errorf("pod label %s = %q, want %q", k, pod.Labels[k], want)
		}
	}
	var secret corev1.Secret
	k1Get(t, c, ns, "run-a-runner-token", &secret)
	if string(secret.Data["token"]) != token {
		t.Fatal("the token Secret does not hold the run's token")
	}
	var job corev1.ConfigMap
	k1Get(t, c, ns, "run-a-runner-job", &job)
	if !bytes.Contains(job.BinaryData["agent.json"], []byte("you develop")) {
		t.Fatalf("job ConfigMap lacks the agent: %v", job.BinaryData)
	}
	for _, v := range job.BinaryData {
		if bytes.Contains(v, []byte(token)) {
			t.Fatal("the run token leaked into the job ConfigMap")
		}
	}
	for _, e := range pod.Spec.Containers[0].Env {
		if e.Value == token {
			t.Fatal("the run token is a literal in the pod spec")
		}
	}
	env := map[string]string{}
	for _, e := range pod.Spec.Containers[0].Env {
		env[e.Name] = e.Value
	}
	if env["FACTORY_RUNTIME_URL"] != p.RuntimeURL || env["FACTORY_BASE_COMMIT"] != base || env["FACTORY_RUN"] != "run-a" {
		t.Fatalf("runner env = %v", env)
	}
}

// AC-K1-6: the runner pod is hardened in its spec: no ServiceAccount token, the dedicated ServiceAccount, non-root,
// read-only root filesystem, every capability dropped, no privilege escalation, RuntimeDefault seccomp, no host path,
// restartPolicy Never, bounded by the run's TTL; the API server accepts it; and it carries no git credential — only the
// run token (from its Secret) and the listener's CA.
func TestAC_K1_6_RunnerPodIsHardened(t *testing.T) {
	c := definitionClient(t)
	ns := k1RunNamespace(t, c)
	repo, base, _ := candidateRepo(t)
	p := k1Provider(c, ns, &backend.RunFiles{Root: t.TempDir()}, &k1Logs{}, tokens.NewIssuer())
	k1Start(t, p, k1Spec("run-h", "uid-h", repo, base), "tok")
	var pod corev1.Pod
	k1Get(t, c, ns, "run-h-runner", &pod)
	s := pod.Spec
	if s.AutomountServiceAccountToken == nil || *s.AutomountServiceAccountToken || s.ServiceAccountName != "factory-runner" {
		t.Fatal("the pod mounts a ServiceAccount token or uses another ServiceAccount")
	}
	if s.RestartPolicy != corev1.RestartPolicyNever || s.ActiveDeadlineSeconds == nil || *s.ActiveDeadlineSeconds != 600 {
		t.Fatal("the pod is not run-once and TTL-bounded")
	}
	if s.SecurityContext == nil || s.SecurityContext.RunAsNonRoot == nil || !*s.SecurityContext.RunAsNonRoot ||
		s.SecurityContext.SeccompProfile == nil || s.SecurityContext.SeccompProfile.Type != corev1.SeccompProfileTypeRuntimeDefault {
		t.Fatal("pod security context is not non-root with RuntimeDefault seccomp")
	}
	if len(s.InitContainers) != 1 || len(s.Containers) != 1 {
		t.Fatal("want one workspace init container and one runner")
	}
	for _, ctr := range append(append([]corev1.Container{}, s.InitContainers...), s.Containers...) {
		sc := ctr.SecurityContext
		if sc == nil || sc.ReadOnlyRootFilesystem == nil || !*sc.ReadOnlyRootFilesystem || sc.AllowPrivilegeEscalation == nil ||
			*sc.AllowPrivilegeEscalation || sc.Capabilities == nil || len(sc.Capabilities.Drop) != 1 || sc.Capabilities.Drop[0] != "ALL" ||
			sc.RunAsNonRoot == nil || !*sc.RunAsNonRoot {
			t.Fatalf("container %s is not hardened: %+v", ctr.Name, sc)
		}
		if ctr.Image != p.Image {
			t.Fatalf("container %s image = %q", ctr.Name, ctr.Image)
		}
		for _, e := range ctr.Env {
			// The only git configuration is marking the checkout a safe directory (command scope; ADR-0187 Q7).
			if e.Name == "GIT_CONFIG_KEY_0" && e.Value != "safe.directory" {
				t.Fatalf("container %s gets git configuration %s=%s", ctr.Name, e.Name, e.Value)
			}
			if strings.Contains(strings.ToUpper(e.Name), "GIT") && e.Name != "FACTORY_BASE_COMMIT" && !strings.HasPrefix(e.Name, "GIT_CONFIG_") {
				t.Fatalf("container %s gets git configuration %s", ctr.Name, e.Name)
			}
			if e.ValueFrom != nil && (e.ValueFrom.SecretKeyRef == nil || e.ValueFrom.SecretKeyRef.Name != "run-h-runner-token") {
				t.Fatalf("container %s reads %s from elsewhere than the run token Secret", ctr.Name, e.Name)
			}
		}
	}
	for _, v := range s.Volumes {
		if v.HostPath != nil {
			t.Fatalf("volume %s is a host path", v.Name)
		}
		if v.Secret != nil && v.Secret.SecretName != "factory-runtime-ca" {
			t.Fatalf("volume %s mounts secret %s", v.Name, v.Secret.SecretName)
		}
	}
}

// k1Listener serves the shared runtime mux with the real token issuer and run files on an insecure listener.
func k1Listener(t *testing.T, issuer tokens.Issuer, files *backend.RunFiles, maxExport int64) string {
	t.Helper()
	mux := services.NewMux(services.Handlers{ModelProxy: k1Marker("proxy"), MCP: k1Marker("mcp"), Outputs: k1Marker("outputs"),
		Workspace: &services.WorkspaceHandler{Verifier: issuer, Bundles: files},
		Export:    &services.ExportHandler{Verifier: issuer, Sink: files, MaxBytes: maxExport},
		Events:    &services.EventsHandler{Verifier: issuer, Sink: files, MaxBatchBytes: 64 << 10},
		Result:    &services.ResultHandler{Verifier: issuer, Sink: files, MaxBytes: 64 << 10},
		Audiences: issuer.(tokens.AudienceVerifier)})
	base, _ := k1Serve(t, services.RuntimeListener{Insecure: true}, mux, nil)
	return base
}

func k1Do(t *testing.T, method, url, token string, body []byte) (int, []byte) {
	t.Helper()
	req, _ := http.NewRequest(method, url, bytes.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, out
}

// AC-K1-7: GET /workspace/bundle on the runtime listener serves, for the token's run only, a git bundle of the run's
// start commit (cloned it is exactly that commit, with no remote back to the factory); a run with no code state gets
// 204; no or an unknown token is 401; the route is read-only (POST is 405).
func TestAC_K1_7_WorkspaceBundleOverTheRuntimeListener(t *testing.T) {
	c := definitionClient(t)
	ns := k1RunNamespace(t, c)
	repo, base, _ := candidateRepo(t)
	issuer := tokens.NewIssuer()
	files := &backend.RunFiles{Root: t.TempDir()}
	p := k1Provider(c, ns, files, &k1Logs{}, issuer)
	tokA, _ := issuer.Issue("run-w", tokens.Grant{Audience: tokens.AudienceRun})
	tokB, _ := issuer.Issue("run-empty", tokens.Grant{Audience: tokens.AudienceRun})
	k1Start(t, p, k1Spec("run-w", "uid-w", repo, base), tokA)
	k1Start(t, p, k1Spec("run-empty", "uid-e", "", ""), tokB)
	url := k1Listener(t, issuer, files, 1<<20) + services.WorkspacePath

	code, bundle := k1Do(t, http.MethodGet, url, tokA, nil)
	if code != http.StatusOK || len(bundle) == 0 {
		t.Fatalf("bundle: %d", code)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "ws.bundle")
	if err := os.WriteFile(path, bundle, 0o600); err != nil {
		t.Fatal(err)
	}
	gitRun(t, dir, "clone", "-q", path, "clone")
	if got := trim(gitRun(t, filepath.Join(dir, "clone"), "rev-parse", "HEAD")); got != base {
		t.Fatalf("bundle HEAD = %s, want the start commit %s", got, base)
	}
	if code, _ := k1Do(t, http.MethodGet, url, tokB, nil); code != http.StatusNoContent {
		t.Fatalf("a run with no code state: %d, want 204", code)
	}
	for _, tok := range []string{"", "forged"} {
		if code, _ := k1Do(t, http.MethodGet, url, tok, nil); code != http.StatusUnauthorized {
			t.Fatalf("token %q: %d, want 401", tok, code)
		}
	}
	if code, _ := k1Do(t, http.MethodPost, url, tokA, []byte("x")); code != http.StatusMethodNotAllowed {
		t.Fatalf("POST bundle: %d, want 405", code)
	}
}

// AC-K1-8: POST /export on the runtime listener stores the token's run's export once: no or an unknown token is 401,
// the first upload is 201, the same bytes again 200, different bytes 409, an upload above the bound 413; the run's
// Export then names the stored bundle, and the existing ingest policy turns it into a commit on the start commit.
func TestAC_K1_8_ExportUploadOverTheRuntimeListener(t *testing.T) {
	c := definitionClient(t)
	ns := k1RunNamespace(t, c)
	repo, base, _ := candidateRepo(t)
	issuer := tokens.NewIssuer()
	files := &backend.RunFiles{Root: t.TempDir()}
	p := k1Provider(c, ns, files, &k1Logs{}, issuer)
	tok, _ := issuer.Issue("run-x", tokens.Grant{Audience: tokens.AudienceRun})
	run := k1Start(t, p, k1Spec("run-x", "uid-x", repo, base), tok)
	url := k1Listener(t, issuer, files, 1<<20) + services.ExportPath

	// The runner's export: a commit on the start commit, bundled as the data plane's GitExporter does.
	work := t.TempDir()
	gitRun(t, work, "clone", "-q", repo, "w")
	w := filepath.Join(work, "w")
	gitRun(t, w, "checkout", "-q", "--detach", base)
	if err := os.WriteFile(filepath.Join(w, "CHANGE.md"), []byte("change\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, w, "add", "-A")
	gitRun(t, w, "commit", "-q", "-m", "run change")
	gitRun(t, w, "bundle", "create", "-q", filepath.Join(work, "export.bundle"), "HEAD")
	bundle, err := os.ReadFile(filepath.Join(work, "export.bundle"))
	if err != nil {
		t.Fatal(err)
	}

	for _, tk := range []string{"", "forged"} {
		if code, _ := k1Do(t, http.MethodPost, url, tk, bundle); code != http.StatusUnauthorized {
			t.Fatalf("token %q: %d, want 401", tk, code)
		}
	}
	if exp, _ := run.Export(context.Background()); exp.Path != "" {
		t.Fatal("an export exists before the upload")
	}
	if code, _ := k1Do(t, http.MethodPost, url, tok, bundle); code != http.StatusCreated {
		t.Fatalf("first upload: %d, want 201", code)
	}
	if code, _ := k1Do(t, http.MethodPost, url, tok, bundle); code != http.StatusOK {
		t.Fatalf("repeated upload: %d, want 200", code)
	}
	if code, _ := k1Do(t, http.MethodPost, url, tok, append(bundle, 'x')); code != http.StatusConflict {
		t.Fatalf("different upload: %d, want 409", code)
	}
	if code, _ := k1Do(t, http.MethodGet, url, tok, nil); code != http.StatusMethodNotAllowed {
		t.Fatalf("GET export: %d, want 405", code)
	}
	tokBig, _ := issuer.Issue("run-big", tokens.Grant{Audience: tokens.AudienceRun})
	k1Start(t, p, k1Spec("run-big", "uid-big", repo, base), tokBig)
	if code, _ := k1Do(t, http.MethodPost, url, tokBig, bytes.Repeat([]byte("a"), 2<<20)); code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized upload: %d, want 413", code)
	}

	exp, err := run.Export(context.Background())
	if err != nil || exp.Path == "" {
		t.Fatalf("run export = %+v, %v", exp, err)
	}
	commit, err := (&ingest.GitBundleIngest{Root: t.TempDir()}).Ingest(context.Background(), "run-x", exp)
	if err != nil {
		t.Fatal(err)
	}
	mirror := filepath.Join(work, "check")
	gitRun(t, work, "clone", "-q", exp.Path, "check")
	if parent := trim(gitRun(t, mirror, "rev-parse", trim(commit)+"^")); parent != base {
		t.Fatalf("ingested commit's parent = %s, want the start commit %s", parent, base)
	}
}

// k1PostResult reports a run's result the way the runner does, through the run file exchange behind the runtime route.
func k1PostResult(t *testing.T, files *backend.RunFiles, run, body string) {
	t.Helper()
	if _, err := files.StoreResult(run, false, strings.NewReader(body), 1<<20); err != nil {
		t.Fatal(err)
	}
}

// k1FlakyClient fails reads of pods while fail is set: an API outage.
type k1FlakyClient struct {
	client.Client
	fail atomic.Bool
}

func (f *k1FlakyClient) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	if _, ok := obj.(*corev1.Pod); ok && f.fail.Load() {
		return fmt.Errorf("the API server is unavailable")
	}
	return f.Client.Get(ctx, key, obj, opts...)
}

// AC-K1-9: a kubernetes run never stalls: a pending or running pod without a result is not done; the result the run
// posted is its result (parsed as untrusted input) with the events it posted, and its token Secret is then deleted; a
// pod in a terminal phase without a result is an infrastructure failure after a bounded grace (with the log tail as
// diagnostics), one whose init step failed (the network canary, the workspace fetch) at once with that step's reason,
// one that disappeared at once; an API error is returned, never taken for the run's end.
func TestAC_K1_9_RunStateNeverStalls(t *testing.T) {
	c := &k1FlakyClient{Client: definitionClient(t)}
	ns := k1RunNamespace(t, c)
	logs := &k1Logs{}
	files := &backend.RunFiles{Root: t.TempDir()}
	p := k1Provider(c, ns, files, logs, tokens.NewIssuer())
	now := time.Now()
	p.Now = func() time.Time { return now }
	p.TerminalGrace = time.Minute
	ctx := context.Background()

	run := k1Start(t, p, k1Spec("run-p", "uid-p", "", ""), "tok")
	if _, done, err := run.Poll(ctx); done || err != nil {
		t.Fatalf("pending pod: done=%v err=%v", done, err)
	}
	k1SetPhase(t, c, ns, "run-p-runner", corev1.PodRunning)
	if _, err := files.AppendEvents("run-p", []runtimepkg.Event{{Seq: 1, Role: "assistant", Content: "working"}}); err != nil {
		t.Fatal(err)
	}
	if _, done, _ := run.Poll(ctx); done {
		t.Fatal("a running pod without a result is done")
	}
	c.fail.Store(true)
	if _, done, err := run.Poll(ctx); done || err == nil {
		t.Fatalf("an API error: done=%v err=%v, want an error and not done", done, err)
	}
	c.fail.Store(false)
	k1PostResult(t, files, "run-p", `{"status":"succeeded","outcome":"pass","message":"run completed"}`)
	res, done, err := run.Poll(ctx)
	if err != nil || !done || res.Status != runtimepkg.RunSucceeded || res.Outcome != "pass" {
		t.Fatalf("posted result: %+v done=%v err=%v", res, done, err)
	}
	if events, _ := run.Events(ctx, 0); len(events) != 1 || events[0].Content != "working" {
		t.Fatalf("events = %+v", events)
	}
	if !k1Gone(t, c, ns, "run-p-runner-token", &corev1.Secret{}) {
		t.Fatal("the token Secret outlived the run")
	}

	failed := k1Start(t, p, k1Spec("run-f", "uid-f", "", ""), "tok")
	k1SetPhase(t, c, ns, "run-f-runner", corev1.PodFailed)
	logs.set("run-f-runner", "Error: cannot find module\n")
	if _, done, _ := failed.Poll(ctx); done {
		t.Fatal("a terminal pod without a result failed inside the grace")
	}
	now = now.Add(2 * time.Minute)
	res, done, _ = failed.Poll(ctx)
	if !done || res.Status != runtimepkg.RunFailed || res.FailureClass != runtimepkg.FailureInfrastructure ||
		!strings.Contains(res.Message, "cannot find module") {
		t.Fatalf("terminal pod without a result after the grace: %+v done=%v", res, done)
	}

	// A failed init step (the network canary, a fetch that was never accepted) is an infrastructure failure at once,
	// with the step's own reason.
	canary := k1Start(t, p, k1Spec("run-c", "uid-c", "", ""), "tok")
	var cp corev1.Pod
	k1Get(t, c, ns, "run-c-runner", &cp)
	cp.Status.Phase = corev1.PodFailed
	cp.Status.InitContainerStatuses = []corev1.ContainerStatus{{Name: "workspace", Image: cp.Spec.InitContainers[0].Image,
		State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 1,
			Message: "network isolation is not enforced: a connection to 1.1.1.1:443 succeeded after 2004 ms"}}}}
	if err := c.Status().Update(ctx, &cp); err != nil {
		t.Fatal(err)
	}
	res, done, _ = canary.Poll(ctx)
	if !done || res.FailureClass != runtimepkg.FailureInfrastructure || !strings.Contains(res.Message, "network isolation is not enforced") {
		t.Fatalf("failed init step: %+v", res)
	}

	gone := k1Start(t, p, k1Spec("run-g", "uid-g", "", ""), "tok")
	if err := c.Delete(ctx, &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "run-g-runner", Namespace: ns}}, client.GracePeriodSeconds(0)); err != nil {
		t.Fatal(err)
	}
	res, done, _ = gone.Poll(ctx)
	if !done || res.FailureClass != runtimepkg.FailureInfrastructure || !strings.Contains(res.Message, "disappeared") {
		t.Fatalf("pod gone: %+v", res)
	}
}

// AC-K1-10: a restarted manager (a new provider and a new in-memory token issuer) reattaches to a run's pod by its
// deterministic name — no second pod, the delivered token unchanged — and the pod's token keeps verifying for that
// run, because the token is re-adopted from the run's token Secret rather than held only in memory.
func TestAC_K1_10_RestartReattachesAndKeepsTheToken(t *testing.T) {
	c := definitionClient(t)
	ns := k1RunNamespace(t, c)
	files := &backend.RunFiles{Root: t.TempDir()}
	before := tokens.NewIssuer()
	tok, _ := before.Ensure("run-r", tokens.Grant{Audience: tokens.AudienceRun})
	k1Start(t, k1Provider(c, ns, files, &k1Logs{}, before), k1Spec("run-r", "uid-r", "", ""), tok)
	var pod corev1.Pod
	k1Get(t, c, ns, "run-r-runner", &pod)

	after := tokens.NewIssuer() // the restart lost every in-memory token
	if _, ok := after.Verify(tok); ok {
		t.Fatal("precondition: a fresh issuer knows the token")
	}
	fresh, _ := after.Ensure("run-r", tokens.Grant{Audience: tokens.AudienceRun}) // what the controller does on every reconcile
	k1Start(t, k1Provider(c, ns, files, &k1Logs{}, after), k1Spec("run-r", "uid-r", "", ""), fresh)

	var again corev1.Pod
	k1Get(t, c, ns, "run-r-runner", &again)
	if again.UID != pod.UID {
		t.Fatal("the restart created a new runner pod")
	}
	var secret corev1.Secret
	k1Get(t, c, ns, "run-r-runner-token", &secret)
	if string(secret.Data["token"]) != tok {
		t.Fatal("the restart replaced the delivered token")
	}
	if run, ok := after.Verify(tok); !ok || run != "run-r" {
		t.Fatalf("the pod's token after the restart: run=%q ok=%v", run, ok)
	}
	if again, _ := after.Ensure("run-r", tokens.Grant{Audience: tokens.AudienceRun}); again != tok {
		t.Fatal("Ensure does not renew the adopted token")
	}
}

// AC-K1-11: through the AgentRun controller, the kubernetes backend runs an AgentRun end to end without cross-namespace
// owner references: the run gets a cleanup finalizer and its pod; its posted events reach only the reported transcript
// (rule 14); a posted success makes it Succeeded, removes the token
// Secret and revokes the token in the issuer; deleting the AgentRun removes its pod and job ConfigMap before the finalizer is released; a run whose
// pod vanished fails with reason InfrastructureFailure.
func TestAC_K1_11_AgentRunLifecycleOnKubernetes(t *testing.T) {
	c := &k1FlakyClient{Client: definitionClient(t)}
	ns := k1RunNamespace(t, c)
	logs := &k1Logs{}
	issuer := tokens.NewIssuer()
	p := k1Provider(c, ns, &backend.RunFiles{Root: t.TempDir()}, logs, issuer)
	events := record.NewFakeRecorder(16)
	record14 := transcript.NewMemory()
	r := &controller.AgentRunReconciler{Client: c, Scheme: c.Scheme(), Provider: p, Tokens: issuer, Events: events, Recorder: record14}
	ctx := context.Background()

	mk := func(name string) types.NamespacedName {
		run := &factoryv1.AgentRun{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"}, Spec: factoryv1.AgentRunSpec{
			WorkItemRef: factoryv1.LocalRef{Name: "item-k1"}, AgentRef: factoryv1.LocalRef{Name: "developer"},
			Stage: "implement", Step: "edit", MaxSteps: 10, TTLSeconds: 600}}
		if err := c.Create(ctx, run); err != nil {
			t.Fatal(err)
		}
		return types.NamespacedName{Namespace: "default", Name: name}
	}
	reconcile := func(key types.NamespacedName) {
		t.Helper()
		if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: key}); err != nil {
			t.Fatalf("reconcile %s: %v", key.Name, err)
		}
	}
	get := func(key types.NamespacedName) *factoryv1.AgentRun {
		t.Helper()
		var run factoryv1.AgentRun
		if err := c.Get(ctx, key, &run); err != nil {
			t.Fatal(err)
		}
		return &run
	}

	key := mk("k1-run-ok")
	for i := 0; i < 3; i++ {
		reconcile(key)
	}
	run := get(key)
	if run.Status.Phase != factoryv1.RunRunning || len(run.Finalizers) == 0 {
		t.Fatalf("phase=%q finalizers=%v, want Running with the cleanup finalizer", run.Status.Phase, run.Finalizers)
	}
	var pod corev1.Pod
	k1Get(t, c, ns, "k1-run-ok-runner", &pod)
	if len(pod.OwnerReferences) != 0 {
		t.Fatal("the runner pod has an owner reference across namespaces")
	}
	// An API outage while observing the pod backs off with a Warning; it never fails the run.
	c.fail.Store(true)
	if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: key}); err == nil {
		t.Fatal("a poll error did not back off")
	}
	c.fail.Store(false)
	if got := get(key); got.Status.Phase != factoryv1.RunRunning {
		t.Fatalf("a poll error changed the phase to %q", got.Status.Phase)
	}
	select {
	case e := <-events.Events:
		if !strings.Contains(e, "PollFailed") && !strings.Contains(e, "BackendUnavailable") {
			t.Fatalf("event = %q, want a backoff Warning", e)
		}
	default:
		t.Fatal("no Warning event for the poll error")
	}
	var secret corev1.Secret
	k1Get(t, c, ns, "k1-run-ok-runner-token", &secret)
	runToken := string(secret.Data["token"])
	if r, ok := issuer.Verify(runToken); !ok || r != "k1-run-ok" {
		t.Fatal("the delivered token does not verify while the run runs")
	}
	if _, err := p.Files.AppendEvents("k1-run-ok", []runtimepkg.Event{{Seq: 1, Role: "assistant", Content: "posted by the runner"}}); err != nil {
		t.Fatal(err)
	}
	k1SetPhase(t, c, ns, "k1-run-ok-runner", corev1.PodSucceeded)
	k1PostResult(t, p.Files, "k1-run-ok", `{"status":"succeeded","message":"run completed"}`)
	reconcile(key)
	// Rule 14: what the runner posted is the runtime's report, never the factory's observed record.
	entries, err := record14.Entries(ctx, "k1-run-ok")
	if err != nil {
		t.Fatal(err)
	}
	var reported int
	for _, e := range entries {
		if e.Content == "posted by the runner" {
			if e.Source != transcript.Reported {
				t.Fatalf("a posted event was recorded as %q", e.Source)
			}
			reported++
		}
	}
	if reported != 1 {
		t.Fatalf("posted event recorded %d times as reported, want 1 (entries %+v)", reported, entries)
	}
	if got := get(key); got.Status.Phase != factoryv1.RunSucceeded {
		t.Fatalf("phase = %q (%s), want Succeeded", got.Status.Phase, got.Status.Message)
	}
	if !k1Gone(t, c, ns, "k1-run-ok-runner-token", &corev1.Secret{}) {
		t.Fatal("the token Secret outlived the run")
	}
	if _, ok := issuer.Verify(runToken); ok {
		t.Fatal("the issuer still honours the token of an ended run")
	}

	if err := c.Delete(ctx, get(key)); err != nil {
		t.Fatal(err)
	}
	reconcile(key)
	if !k1Gone(t, c, ns, "k1-run-ok-runner", &corev1.Pod{}) || !k1Gone(t, c, ns, "k1-run-ok-runner-job", &corev1.ConfigMap{}) {
		t.Fatal("deleting the AgentRun left its pod or job ConfigMap")
	}
	if err := c.Get(ctx, key, &factoryv1.AgentRun{}); !apierrors.IsNotFound(err) {
		t.Fatalf("the AgentRun was not released: %v", err)
	}

	lost := mk("k1-run-lost")
	reconcile(lost)
	reconcile(lost)
	if err := c.Delete(ctx, &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "k1-run-lost-runner", Namespace: ns}}, client.GracePeriodSeconds(0)); err != nil {
		t.Fatal(err)
	}
	reconcile(lost)
	got := get(lost)
	if got.Status.Phase != factoryv1.RunFailed {
		t.Fatalf("lost pod: phase %q", got.Status.Phase)
	}
	var reason string
	for _, cond := range got.Status.Conditions {
		if cond.Type == "Ready" {
			reason = cond.Reason
		}
	}
	if reason != "InfrastructureFailure" {
		t.Fatalf("lost pod: reason %q, want InfrastructureFailure", reason)
	}
}

// AC-K1-16: the runner's report routes (and every other runtime route) are not on the UI listener: with a valid run
// token, the UI API answers 404 or 405 for each — never accepts an upload.
func TestAC_K1_16_RuntimeRoutesAreNotOnTheUIListener(t *testing.T) {
	c := definitionClient(t)
	srv := httptest.NewServer(&ui.Handler{Client: c, Recorder: transcript.NewMemory(), Namespace: "default"})
	defer srv.Close()
	issuer := tokens.NewIssuer()
	tok, _ := issuer.Issue("run-ui", tokens.Grant{Audience: tokens.AudienceRun})
	for _, path := range services.Routes {
		for _, method := range []string{http.MethodGet, http.MethodPost} {
			code, _ := k1Do(t, method, srv.URL+path, tok, []byte(`{"export":"none","result":{"status":"succeeded"}}`))
			if code != http.StatusNotFound && code != http.StatusMethodNotAllowed {
				t.Errorf("UI listener %s %s = %d, want 404/405", method, path, code)
			}
		}
	}
}

// AC-K1-17: the runner reports over authenticated routes in order export → result → end: its events are appended in
// sequence (a retried batch is idempotent, a batch beyond the bound is 413); a result that says it exported code is
// refused (412) until the export is stored; the result is stored once (same bytes 200, different 409); after it, no
// export or events are accepted (409) — the result seals the export, and one that states "none" has none; only then
// does the run end (its token Secret is removed).
func TestAC_K1_17_ReportOrderingAndIdempotency(t *testing.T) {
	c := definitionClient(t)
	ns := k1RunNamespace(t, c)
	issuer := tokens.NewIssuer()
	files := &backend.RunFiles{Root: t.TempDir()}
	p := k1Provider(c, ns, files, &k1Logs{}, issuer)
	tok, _ := issuer.Issue("run-o", tokens.Grant{Audience: tokens.AudienceRun})
	run := k1Start(t, p, k1Spec("run-o", "uid-o", "", ""), tok)
	base := k1Listener(t, issuer, files, 1<<20)
	ctx := context.Background()

	batch := func(from, to int) []byte {
		var events []string
		for i := from; i <= to; i++ {
			events = append(events, fmt.Sprintf(`{"seq":%d,"role":"assistant","content":"e%d"}`, i, i))
		}
		return []byte(`{"events":[` + strings.Join(events, ",") + `]}`)
	}
	for _, b := range [][]byte{batch(1, 3), batch(1, 3), batch(3, 5)} {
		if code, body := k1Do(t, http.MethodPost, base+services.EventsPath, tok, b); code != http.StatusNoContent {
			t.Fatalf("events: %d %s", code, body)
		}
	}
	if events, _ := run.Events(ctx, 0); len(events) != 5 || events[4].Content != "e5" {
		t.Fatalf("events after a retried batch = %+v, want 1..5 once", events)
	}
	if code, _ := k1Do(t, http.MethodPost, base+services.EventsPath, tok, bytes.Repeat([]byte("x"), 128<<10)); code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized batch: %d, want 413", code)
	}
	if code, _ := k1Do(t, http.MethodPost, base+services.EventsPath, "", batch(6, 6)); code != http.StatusUnauthorized {
		t.Fatalf("events without a token: %d", code)
	}

	result := []byte(`{"export":"uploaded","result":{"status":"succeeded","message":"done"}}`)
	if code, _ := k1Do(t, http.MethodPost, base+services.ResultPath, tok, result); code != http.StatusPreconditionFailed {
		t.Fatalf("result before its export: %d, want 412", code)
	}
	if _, done, _ := run.Poll(ctx); done {
		t.Fatal("the run ended before its result was accepted")
	}
	if code, _ := k1Do(t, http.MethodPost, base+services.ExportPath, tok, []byte("BUNDLE")); code != http.StatusCreated {
		t.Fatalf("export: %d", code)
	}
	if code, _ := k1Do(t, http.MethodPost, base+services.ResultPath, tok, result); code != http.StatusCreated {
		t.Fatalf("result after its export: %d, want 201", code)
	}
	if code, _ := k1Do(t, http.MethodPost, base+services.ResultPath, tok, result); code != http.StatusOK {
		t.Fatalf("same result again: %d, want 200", code)
	}
	other := []byte(`{"export":"none","result":{"status":"failed","message":"changed my mind"}}`)
	if code, _ := k1Do(t, http.MethodPost, base+services.ResultPath, tok, other); code != http.StatusConflict {
		t.Fatalf("different result: %d, want 409", code)
	}
	if code, _ := k1Do(t, http.MethodPost, base+services.EventsPath, tok, batch(6, 6)); code != http.StatusConflict {
		t.Fatalf("events after the result: %d, want 409", code)
	}
	if code, _ := k1Do(t, http.MethodPost, base+services.ResultPath, tok, []byte(`{"result":{}}`)); code != http.StatusBadRequest {
		t.Fatalf("a result without its export statement: %d, want 400", code)
	}
	res, done, err := run.Poll(ctx)
	if err != nil || !done || res.Status != runtimepkg.RunSucceeded || res.Message != "done" {
		t.Fatalf("poll after the result: %+v %v %v", res, done, err)
	}
	if !k1Gone(t, c, ns, "run-o-runner-token", &corev1.Secret{}) {
		t.Fatal("the run did not end after its result")
	}

	// A run without code states "none" and is accepted without an export; an export after its result is refused.
	tokN, _ := issuer.Issue("run-n", tokens.Grant{Audience: tokens.AudienceRun})
	k1Start(t, p, k1Spec("run-n", "uid-n", "", ""), tokN)
	if code, _ := k1Do(t, http.MethodPost, base+services.ResultPath, tokN, []byte(`{"export":"none","result":{"status":"succeeded"}}`)); code != http.StatusCreated {
		t.Fatalf("result with no export: %d", code)
	}
	if code, _ := k1Do(t, http.MethodPost, base+services.ExportPath, tokN, []byte("LATE")); code != http.StatusConflict {
		t.Fatalf("export after the result: %d, want 409", code)
	}
	// The result seals the export: the same export again after the result is refused too.
	if code, _ := k1Do(t, http.MethodPost, base+services.ExportPath, tok, []byte("BUNDLE")); code != http.StatusConflict {
		t.Fatalf("the same export after the result: %d, want 409", code)
	}
	// A result that states "none" has no export, even when a bundle was uploaded before it.
	tokS, _ := issuer.Issue("run-s", tokens.Grant{Audience: tokens.AudienceRun})
	sealed := k1Start(t, p, k1Spec("run-s", "uid-s", "", ""), tokS)
	if code, _ := k1Do(t, http.MethodPost, base+services.ExportPath, tokS, []byte("STRAY")); code != http.StatusCreated {
		t.Fatalf("export: %d", code)
	}
	if code, _ := k1Do(t, http.MethodPost, base+services.ResultPath, tokS, []byte(`{"export":"none","result":{"status":"succeeded"}}`)); code != http.StatusCreated {
		t.Fatalf("result: %d", code)
	}
	if exp, _ := sealed.Export(ctx); exp.Path != "" {
		t.Fatalf("a result stating no export still exports %q", exp.Path)
	}
}

// AC-K1-18: a restarted manager adopts a reattached run's token only for what remains of its lifetime (recorded on the
// token Secret): within it the token verifies until it runs out; once expired it is not revived.
func TestAC_K1_18_AdoptedTokenKeepsItsRemainingTTL(t *testing.T) {
	c := definitionClient(t)
	ns := k1RunNamespace(t, c)
	files := &backend.RunFiles{Root: t.TempDir()}
	start := time.Now()
	first := k1Provider(c, ns, files, &k1Logs{}, tokens.NewIssuer())
	first.Now = func() time.Time { return start }
	k1Start(t, first, k1Spec("run-t", "uid-t", "", ""), "tok-t") // TTL 600s
	var secret corev1.Secret
	k1Get(t, c, ns, "run-t-runner-token", &secret)
	if secret.Annotations[backend.AnnotationTokenIssued] == "" || secret.Annotations[backend.AnnotationTokenExpires] == "" {
		t.Fatalf("token Secret annotations = %v", secret.Annotations)
	}

	late := tokens.NewIssuer()
	p := k1Provider(c, ns, files, &k1Logs{}, late)
	p.Now = func() time.Time { return start.Add(599 * time.Second) } // about one second left
	k1Start(t, p, k1Spec("run-t", "uid-t", "", ""), "fresh")
	if _, ok := late.Verify("tok-t"); !ok {
		t.Fatal("a token with time left was not adopted")
	}
	time.Sleep(2 * time.Second)
	if _, ok := late.Verify("tok-t"); ok {
		t.Fatal("the adopted token outlived its remaining lifetime")
	}

	expired := tokens.NewIssuer()
	q := k1Provider(c, ns, files, &k1Logs{}, expired)
	q.Now = func() time.Time { return start.Add(601 * time.Second) }
	k1Start(t, q, k1Spec("run-t", "uid-t", "", ""), "fresh")
	if _, ok := expired.Verify("tok-t"); ok {
		t.Fatal("an expired token was revived")
	}
}

// AC-K1-19: concurrent export uploads of one run store exactly one: of many different uploads one gets 201 and the
// rest 409; of many identical uploads one gets 201 and the rest 200.
func TestAC_K1_19_ConcurrentExportsStoreOnce(t *testing.T) {
	c := definitionClient(t)
	ns := k1RunNamespace(t, c)
	issuer := tokens.NewIssuer()
	files := &backend.RunFiles{Root: t.TempDir()}
	p := k1Provider(c, ns, files, &k1Logs{}, issuer)
	base := k1Listener(t, issuer, files, 1<<20)
	for _, same := range []bool{false, true} {
		run := fmt.Sprintf("run-c-%v", same)
		tok, _ := issuer.Issue(run, tokens.Grant{Audience: tokens.AudienceRun})
		k1Start(t, p, k1Spec(run, "uid-"+run, "", ""), tok)
		codes := make(chan int, 16)
		var wg sync.WaitGroup
		for i := 0; i < 16; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				body := []byte("BUNDLE")
				if !same {
					body = []byte(fmt.Sprintf("BUNDLE-%d", i))
				}
				code, _ := k1Do(t, http.MethodPost, base+services.ExportPath, tok, body)
				codes <- code
			}(i)
		}
		wg.Wait()
		close(codes)
		count := map[int]int{}
		for code := range codes {
			count[code]++
		}
		rest := http.StatusConflict
		if same {
			rest = http.StatusOK
		}
		if count[http.StatusCreated] != 1 || count[rest] != 15 {
			t.Fatalf("same=%v: status counts %v, want one 201 and 15 × %d", same, count, rest)
		}
	}
}
