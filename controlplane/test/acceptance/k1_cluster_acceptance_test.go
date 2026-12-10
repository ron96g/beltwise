package acceptance

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/backend"
)

// The real-cluster acceptance suite of the kubernetes backend (ADR-0080 S3 kill criteria, ADR-0187; K1's closing
// criterion). It is gated: it runs only with FACTORY_KIND_CONTEXT (a kube context it always passes explicitly — never
// the current one) and FACTORY_RUNNER_IMAGE / FACTORY_MANAGER_IMAGE loaded into that cluster (`make test-cluster`).
// The manager is **deployed in the cluster** (config/kind: config/default + config/kubernetes-backend) under its own
// ServiceAccount, with config/runs' Role in the run namespace — no cluster-admin anywhere in the factory's path. The
// test process only plays the human (it creates resources) and the model provider (a scripted OpenAI-compatible server
// the manager reaches on the docker host).
const (
	k1ManagerNS    = "controlplane-system"
	k1RunsNS       = "factory-runs"
	k1Deployment   = "controlplane-controller-manager"
	k1ModelAddr    = "0.0.0.0:18090"
	k1ModelURL     = "http://172.18.0.1:18090/v1"
	k1SeedsInPod   = "/var/lib/factory/k1-seeds"
	k1MirrorsInPod = "/var/lib/factory/mirrors"
)

type k1Cluster struct {
	client    client.Client
	clientset kubernetes.Interface
	context   string
	ca        []byte
}

var (
	k1ClusterOnce sync.Once
	k1ClusterVal  *k1Cluster
	k1ClusterErr  error
)

func (k *k1Cluster) kubectl(stdin []byte, args ...string) (string, error) {
	cmd := exec.Command("kubectl", append([]string{"--context", k.context}, args...)...)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("kubectl %s: %w: %s", strings.Join(args, " "), err, out)
	}
	return string(out), nil
}

func k1Build(dir string) ([]byte, error) {
	kust, _ := filepath.Abs(filepath.Join("..", "..", "bin", "kustomize"))
	return exec.Command(kust, "build", filepath.Join("..", "..", "config", dir)).Output()
}

// k1RealCluster deploys the factory into the kind cluster once: the CRDs, the manager (in-cluster, its own
// ServiceAccount), the runtime listener's TLS Secrets, the run namespace; it waits until the manager is available.
func k1RealCluster(t *testing.T) *k1Cluster {
	t.Helper()
	kctx := os.Getenv("FACTORY_KIND_CONTEXT")
	if kctx == "" || os.Getenv("FACTORY_RUNNER_IMAGE") == "" || os.Getenv("FACTORY_MANAGER_IMAGE") == "" {
		t.Skip("the real-cluster suite needs FACTORY_KIND_CONTEXT, FACTORY_RUNNER_IMAGE and FACTORY_MANAGER_IMAGE (make test-cluster)")
	}
	k1ClusterOnce.Do(func() { k1ClusterVal, k1ClusterErr = k1Deploy(t, kctx) })
	if k1ClusterErr != nil {
		t.Fatalf("deploy the factory into %s: %v", kctx, k1ClusterErr)
	}
	return k1ClusterVal
}

func k1Deploy(t *testing.T, kctx string) (*k1Cluster, error) {
	cfg, err := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(clientcmd.NewDefaultClientConfigLoadingRules(),
		&clientcmd.ConfigOverrides{CurrentContext: kctx}).ClientConfig()
	if err != nil {
		return nil, err
	}
	c, err := client.New(cfg, client.Options{Scheme: testScheme(t)})
	if err != nil {
		return nil, err
	}
	cs, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return nil, err
	}
	k := &k1Cluster{client: c, clientset: cs, context: kctx}
	factory, err := k1Build("kind")
	if err != nil {
		return nil, err
	}
	if _, err := k.kubectl(factory, "apply", "--server-side", "--force-conflicts", "-f", "-"); err != nil {
		return nil, err
	}
	runs, err := k1Build("runs")
	if err != nil {
		return nil, err
	}
	if _, err := k.kubectl(runs, "apply", "-f", "-"); err != nil {
		return nil, err
	}
	// The out-of-cluster dev mode's host allow is gone: only config/runs' policies apply.
	_, _ = k.kubectl(nil, "-n", k1RunsNS, "delete", "networkpolicy", "factory-pods-to-host-runtime", "--ignore-not-found")
	if err := k1EnsureTLS(k); err != nil {
		return nil, err
	}
	// A fresh manager process loads the current image, flags, RBAC and certificate.
	if _, err := k.kubectl(nil, "-n", k1ManagerNS, "rollout", "restart", "deploy/"+k1Deployment); err != nil {
		return nil, err
	}
	if _, err := k.kubectl(nil, "-n", k1ManagerNS, "rollout", "status", "deploy/"+k1Deployment, "--timeout=300s"); err != nil {
		return nil, err
	}
	return k, nil
}

// k1EnsureTLS creates the runtime listener's certificate (SAN factory-runtime, the name the pods use) and its CA in the
// run namespace, once.
func k1EnsureTLS(k *k1Cluster) error {
	ctx := context.Background()
	var ca corev1.Secret
	if err := k.client.Get(ctx, types.NamespacedName{Namespace: k1RunsNS, Name: "factory-runtime-ca"}, &ca); err == nil {
		k.ca = ca.Data["ca.crt"]
		return nil
	} else if !apierrors.IsNotFound(err) {
		return err
	}
	caKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	caTmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "factory-runtime-ca"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().AddDate(1, 0, 0), IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign}
	caDER, _ := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	caCert, _ := x509.ParseCertificate(caDER)
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "factory-runtime"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().AddDate(1, 0, 0),
		DNSNames: []string{"factory-runtime", "controlplane-factory-runtime.controlplane-system.svc"},
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, _ := x509.CreateCertificate(rand.Reader, tmpl, caCert, &key.PublicKey, caKey)
	kder, _ := x509.MarshalECPrivateKey(key)
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})
	tls := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "factory-runtime-tls", Namespace: k1ManagerNS}, Type: corev1.SecretTypeTLS,
		Data: map[string][]byte{"tls.crt": pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
			"tls.key": pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kder})}}
	caSecret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "factory-runtime-ca", Namespace: k1RunsNS},
		Data: map[string][]byte{"ca.crt": caPEM}}
	_ = k.client.Delete(ctx, tls)
	for _, s := range []client.Object{tls, caSecret} {
		if err := k.client.Create(ctx, s); err != nil {
			return err
		}
	}
	k.ca = caPEM
	return nil
}

// k1ManagerPod is the running manager pod's name.
func (k *k1Cluster) managerPod(t *testing.T) string {
	t.Helper()
	var pods corev1.PodList
	for i := 0; i < 120; i++ {
		if err := k.client.List(context.Background(), &pods, client.InNamespace(k1ManagerNS), client.MatchingLabels{"control-plane": "controller-manager"}); err != nil {
			t.Fatal(err)
		}
		for _, p := range pods.Items {
			if p.Status.Phase == corev1.PodRunning && p.DeletionTimestamp.IsZero() {
				for _, c := range p.Status.ContainerStatuses {
					if c.Ready {
						return p.Name
					}
				}
			}
		}
		time.Sleep(time.Second)
	}
	t.Fatal("no ready manager pod")
	return ""
}

var (
	k1WorldOnce sync.Once
	k1WorldErr  error
)

// k1World serves the scripted model on the docker host and creates the definitions the runs need in the cluster.
func k1World(t *testing.T, k *k1Cluster) {
	t.Helper()
	k1WorldOnce.Do(func() {
		upstream := &scriptedUpstream{script: checkoutScript()}
		l, err := net.Listen("tcp", k1ModelAddr)
		if err != nil {
			k1WorldErr = err
			return
		}
		go func() {
			_ = http.Serve(l, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				w.Header().Set("content-type", "text/event-stream")
				_, _ = w.Write(upstream.sse(body))
			}))
		}()
		ctx := context.Background()
		models := map[string]factoryv1.TierModels{}
		for _, tier := range []string{"coding", "reasoning", "fast", "default"} {
			models[tier] = factoryv1.TierModels{Model: "fake-model"}
		}
		objs := []client.Object{
			&factoryv1.ModelProvider{ObjectMeta: metav1.ObjectMeta{Name: "k1-fake", Namespace: "default"},
				Spec: factoryv1.ModelProviderSpec{Type: "openai-compatible", BaseURL: k1ModelURL, Models: models, Default: true}},
			&factoryv1.Agent{ObjectMeta: metav1.ObjectMeta{Name: "developer", Namespace: "default"},
				Spec: factoryv1.AgentSpec{Role: "Developer", Prompt: "You implement the change.", Tools: []string{"read", "write"}}},
			&factoryv1.Repository{ObjectMeta: metav1.ObjectMeta{Name: "k1-app", Namespace: "default"},
				// The remote is never cloned here: the runs are seeded directly (k1Seed); only the checks are read.
				Spec: factoryv1.RepositorySpec{Git: &factoryv1.RepositoryGit{URL: "https://git.example.invalid/k1-app.git"}, Checks: map[string]factoryv1.RepositoryCheck{
					"has-change": {Command: "test -f NOTES.md && grep -q hello README.md", TimeoutMs: 120_000},
					"exit-three": {Command: "test -f NOTES.md && exit 3", TimeoutMs: 120_000},
					// Prints the kernel the check container sees: gVisor's own (ADR-0198).
					"which-kernel": {Command: "dmesg 2>&1 | head -5; echo kernel=$(uname -r)", TimeoutMs: 120_000}}}},
			// A profile asking for kata, which this deployment does not map to an existing RuntimeClass: refused.
			&factoryv1.SandboxProfile{ObjectMeta: metav1.ObjectMeta{Name: "k2-kata", Namespace: "default"},
				Spec: factoryv1.SandboxProfileSpec{Isolation: &factoryv1.SandboxIsolation{Class: "kata"}}},
			&factoryv1.Repository{ObjectMeta: metav1.ObjectMeta{Name: "k2-kata", Namespace: "default"},
				Spec: factoryv1.RepositorySpec{Git: &factoryv1.RepositoryGit{URL: "https://git.example.invalid/k2-kata.git"},
					SandboxRef: &factoryv1.LocalRef{Name: "k2-kata"}}},
		}
		for _, o := range objs {
			err := k.client.Create(ctx, o)
			if apierrors.IsAlreadyExists(err) {
				// A previous run of the suite left it: bring it to this run's definition.
				cur := o.DeepCopyObject().(client.Object)
				if err = k.client.Get(ctx, client.ObjectKeyFromObject(o), cur); err == nil {
					o.SetResourceVersion(cur.GetResourceVersion())
					err = k.client.Update(ctx, o)
				}
			}
			if err != nil {
				k1WorldErr = err
				return
			}
		}
	})
	if k1WorldErr != nil {
		t.Fatal(k1WorldErr)
	}
}

// k1Seed copies a fresh repository into the manager's data root (standing in for a prepared Workspace) and returns
// its path in the pod and its base commit.
func k1Seed(t *testing.T, k *k1Cluster, name string) (string, string) {
	t.Helper()
	repo, base, _ := candidateRepo(t)
	pod := k.managerPod(t)
	dst := k1SeedsInPod + "/" + name
	if _, err := k.kubectl(nil, "-n", k1ManagerNS, "exec", pod, "--", "mkdir", "-p", k1SeedsInPod); err != nil {
		t.Fatal(err)
	}
	if _, err := k.kubectl(nil, "-n", k1ManagerNS, "cp", repo, pod+":"+dst); err != nil {
		t.Fatal(err)
	}
	return dst, base
}

func k1ClusterName(prefix string) string {
	return prefix + "-" + strconv.FormatInt(time.Now().UnixNano()%1_000_000_000, 36)
}

func k1CreateRun(t *testing.T, k *k1Cluster, name, path, base string) {
	t.Helper()
	k1CreateRunIn(t, k, name, "k1-app", path, base)
}

func k1CreateRunIn(t *testing.T, k *k1Cluster, name, repository, path, base string) {
	t.Helper()
	run := &factoryv1.AgentRun{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"},
		Spec: factoryv1.AgentRunSpec{WorkItemRef: factoryv1.LocalRef{Name: "item-1"}, AgentRef: factoryv1.LocalRef{Name: "developer"},
			Stage: "implement", Step: "edit", MaxSteps: 20, TTLSeconds: 600,
			Seeds: []factoryv1.Seed{{Repository: repository, Commit: base, Path: path}}}}
	if err := k.client.Create(context.Background(), run); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = k.client.Delete(context.Background(), run) })
}

func k1WaitRun(t *testing.T, k *k1Cluster, name string, until func(*factoryv1.AgentRun) bool, limit time.Duration) *factoryv1.AgentRun {
	t.Helper()
	deadline := time.Now().Add(limit)
	for {
		var run factoryv1.AgentRun
		if err := k.client.Get(context.Background(), types.NamespacedName{Namespace: "default", Name: name}, &run); err != nil {
			t.Fatal(err)
		}
		if until(&run) {
			return &run
		}
		if time.Now().After(deadline) {
			t.Fatalf("run %s: timed out; phase %q, message %q", name, run.Status.Phase, run.Status.Message)
		}
		time.Sleep(time.Second)
	}
}

func k1Terminal(r *factoryv1.AgentRun) bool {
	return r.Status.Phase == factoryv1.RunSucceeded || r.Status.Phase == factoryv1.RunFailed
}

// k1AssertCandidate reads the ingested export in the manager's mirror: the agent's file on top of the base.
func k1AssertCandidate(t *testing.T, k *k1Cluster, got *factoryv1.AgentRun, base string) {
	t.Helper()
	if got.Status.Phase != factoryv1.RunSucceeded || got.Status.ExportRef == "" {
		t.Fatalf("run = %q (%s), exportRef %q", got.Status.Phase, got.Status.Message, got.Status.ExportRef)
	}
	gitDir := "--git-dir=" + k1MirrorsInPod + "/" + got.Name
	pod := k.managerPod(t)
	out, err := k.kubectl(nil, "-n", k1ManagerNS, "exec", pod, "--", "git", gitDir, "show", got.Status.ExportRef+":NOTES.md")
	if err != nil || strings.TrimSpace(out) != trim(checkoutEdit) {
		t.Fatalf("NOTES.md in the candidate = %q (%v)", out, err)
	}
	parent, err := k.kubectl(nil, "-n", k1ManagerNS, "exec", pod, "--", "git", gitDir, "rev-parse", got.Status.ExportRef+"^")
	if err != nil || strings.TrimSpace(parent) != base {
		t.Fatalf("the candidate's parent = %q (%v), want %s", parent, err, base)
	}
}

var (
	k1ExportOnce sync.Once
	k1Export     *factoryv1.AgentRun
	k1CanaryLog  string
)

// k1EndToEnd runs one AgentRun to its end (once) and keeps its runner pod's network canary line.
func k1EndToEnd(t *testing.T, k *k1Cluster) *factoryv1.AgentRun {
	t.Helper()
	k1ExportOnce.Do(func() {
		name := k1ClusterName("k1-e2e")
		path, base := k1Seed(t, k, name)
		k1CreateRun(t, k, name, path, base)
		got := k1WaitRun(t, k, name, k1Terminal, 5*time.Minute)
		k1AssertCandidate(t, k, got, base)
		logs, _ := k.clientset.CoreV1().Pods(k1RunsNS).GetLogs(name+"-runner", &corev1.PodLogOptions{Container: "workspace"}).DoRaw(context.Background())
		k1CanaryLog = string(logs)
		k1Export = got
	})
	if k1Export == nil {
		t.Fatal("the end-to-end run did not complete")
	}
	return k1Export
}

// AC-K1-37: with the manager deployed in the cluster under its own ServiceAccount, an AgentRun completes end to end on
// the kubernetes backend: its runner pod (restricted, isolated run namespace) passes its network canary, fetches its
// workspace bundle over the TLS runtime listener, runs the real OpenCode host against the model proxy, uploads its
// export and posts its result; the in-cluster controller writes the run Succeeded with the ingested candidate commit.
func TestAC_K1_Cluster_37_AgentRunEndToEnd(t *testing.T) {
	k := k1RealCluster(t)
	k1World(t, k)
	got := k1EndToEnd(t, k)
	m := regexp.MustCompile(`network canary passed after (\d+) ms, (\d+) attempt`).FindStringSubmatch(k1CanaryLog)
	if m == nil {
		t.Fatalf("the runner pod's init step did not pass the network canary: %q", k1CanaryLog)
	}
	t.Logf("run %s Succeeded in-cluster, export %s; runner pod canary: %s ms, %s attempt(s)", got.Name, got.Status.ExportRef, m[1], m[2])
}

// AC-K1-38: a pod of the factory in the run namespace (a runner pod's labels, ServiceAccount, hardening and /etc/hosts
// entry for the listener; probing after an init step, as a runner's code does) cannot reach the internet, DNS nor the
// cloud metadata endpoint, while the runtime listener answers it over TLS by the name in its certificate.
func TestAC_K1_Cluster_38_RunnerPodIsIsolated(t *testing.T) {
	k := k1RealCluster(t)
	ctx := context.Background()
	var svc corev1.Service
	if err := k.client.Get(ctx, types.NamespacedName{Namespace: k1ManagerNS, Name: "controlplane-factory-runtime"}, &svc); err != nil {
		t.Fatal(err)
	}
	name := k1ClusterName("k1-probe")
	probe := `const dns=require('node:dns').promises;const t=async u=>{try{const r=await fetch(u,{signal:AbortSignal.timeout(5000)});console.log(u,'REACHED',r.status)}catch(e){console.log(u,'BLOCKED',e.cause?.code||e.name)}};` +
		`(async()=>{for(const u of ['http://1.1.1.1/','http://9.9.9.9/','http://169.254.169.254/latest/meta-data/','https://factory-runtime:9443/run/outputs'])await t(u);` +
		`const r=new dns.Resolver({timeout:3000,tries:1});try{await r.resolve4('example.com');console.log('dns REACHED')}catch(e){console.log('dns',e.code==='ENOTFOUND'?'REACHED':'BLOCKED',e.code)}})()`
	site := backend.PodSite{Namespace: k1RunsNS, ServiceAccount: "factory-runner",
		HostAliases: []corev1.HostAlias{{IP: svc.Spec.ClusterIP, Hostnames: []string{"factory-runtime"}}}}
	ca := []corev1.VolumeMount{{Name: "ca", MountPath: "/var/run/factory/ca", ReadOnly: true}}
	init := corev1.Container{Name: "workspace", Image: os.Getenv("FACTORY_RUNNER_IMAGE"), Command: []string{"sh", "-c", "sleep 5"}}
	main := corev1.Container{Name: "runner", Image: os.Getenv("FACTORY_RUNNER_IMAGE"), Command: []string{"node", "-e", probe},
		Env: []corev1.EnvVar{{Name: "NODE_EXTRA_CA_CERTS", Value: "/var/run/factory/ca/ca.crt"}}, VolumeMounts: ca}
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: k1RunsNS,
		Labels: map[string]string{backend.LabelManagedBy: "software-factory"}},
		Spec: site.PodSpec([]corev1.Container{init}, []corev1.Container{main},
			[]corev1.Volume{{Name: "ca", VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: "factory-runtime-ca"}}}}, 120)}
	if err := k.client.Create(ctx, pod); err != nil {
		t.Fatalf("create the probe pod (PSA restricted admits it): %v", err)
	}
	t.Cleanup(func() { _ = k.client.Delete(ctx, pod, client.GracePeriodSeconds(0)) })
	deadline := time.Now().Add(2 * time.Minute)
	for {
		if err := k.client.Get(ctx, client.ObjectKeyFromObject(pod), pod); err != nil {
			t.Fatal(err)
		}
		if pod.Status.Phase == corev1.PodSucceeded || pod.Status.Phase == corev1.PodFailed {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the probe pod did not finish: %s", pod.Status.Phase)
		}
		time.Sleep(2 * time.Second)
	}
	out, err := k.clientset.CoreV1().Pods(k1RunsNS).GetLogs(name, &corev1.PodLogOptions{Container: "runner"}).DoRaw(ctx)
	if err != nil {
		t.Fatal(err)
	}
	log := string(out)
	t.Logf("probe:\n%s", log)
	for _, blocked := range []string{"http://1.1.1.1/ BLOCKED", "http://9.9.9.9/ BLOCKED", "http://169.254.169.254/latest/meta-data/ BLOCKED", "dns BLOCKED"} {
		if !strings.Contains(log, blocked) {
			t.Errorf("not isolated: want %q", blocked)
		}
	}
	if !strings.Contains(log, "https://factory-runtime:9443/run/outputs REACHED 401") {
		t.Error("the runtime listener is not reachable over TLS by its name from the run namespace (want 401 without a token)")
	}
}

// AC-K1-39: with the in-cluster manager, CheckRuns run as pods against the candidate commit of the end-to-end run, and
// the check container's exit code is the verdict (0 passes, 3 fails with exit code 3).
func TestAC_K1_Cluster_39_CheckRunsAsAPod(t *testing.T) {
	k := k1RealCluster(t)
	k1World(t, k)
	export := k1EndToEnd(t, k)
	ctx := context.Background()
	for _, tc := range []struct {
		check string
		phase factoryv1.CheckRunPhase
		code  int
	}{{"has-change", factoryv1.CheckRunSucceeded, 0}, {"exit-three", factoryv1.CheckRunFailed, 3}} {
		name := k1ClusterName("k1-" + tc.check)
		cr := &factoryv1.CheckRun{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"}, Spec: factoryv1.CheckRunSpec{
			WorkItemRef: factoryv1.LocalRef{Name: "item-1"}, RepositoryRef: factoryv1.LocalRef{Name: "k1-app"}, Check: tc.check,
			Commit: export.Status.ExportRef}}
		if err := k.client.Create(ctx, cr); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = k.client.Delete(ctx, cr) })
		deadline := time.Now().Add(4 * time.Minute)
		for {
			if err := k.client.Get(ctx, client.ObjectKeyFromObject(cr), cr); err != nil {
				t.Fatal(err)
			}
			if cr.Status.Phase == factoryv1.CheckRunSucceeded || cr.Status.Phase == factoryv1.CheckRunFailed {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("check %s: timed out (%s %s)", tc.check, cr.Status.Phase, cr.Status.Message)
			}
			time.Sleep(time.Second)
		}
		if cr.Status.Phase != tc.phase || cr.Status.Evidence == nil || cr.Status.Evidence.ExitCode != tc.code ||
			!strings.Contains(cr.Status.Evidence.Log, "backend=kubernetes") {
			t.Fatalf("check %s: %s %q evidence %+v", tc.check, cr.Status.Phase, cr.Status.Message, cr.Status.Evidence)
		}
		t.Logf("check %s → %s, exit %d", tc.check, cr.Status.Phase, cr.Status.Evidence.ExitCode)
	}
}

// AC-K1-40: a manager restart mid-run reattaches in-cluster: once the runner pod exists, the manager's pod is deleted;
// the Deployment's next manager (new process: new issuer, new listener) finds the runner pod by its deterministic name,
// re-adopts its token from the token Secret, the pod's retries reach it, and the run completes on the same pod.
func TestAC_K1_Cluster_40_RestartReattaches(t *testing.T) {
	k := k1RealCluster(t)
	k1World(t, k)
	name := k1ClusterName("k1-restart")
	path, base := k1Seed(t, k, name)
	old := k.managerPod(t)
	k1CreateRun(t, k, name, path, base)
	ctx := context.Background()
	var first corev1.Pod
	for i := 0; ; i++ {
		if err := k.client.Get(ctx, types.NamespacedName{Namespace: k1RunsNS, Name: name + "-runner"}, &first); err == nil {
			break
		} else if i > 60 {
			t.Fatalf("no runner pod: %v", err)
		}
		time.Sleep(500 * time.Millisecond)
	}
	if _, err := k.kubectl(nil, "-n", k1ManagerNS, "delete", "pod", old, "--wait=true"); err != nil {
		t.Fatal(err)
	}
	restarted := k.managerPod(t)
	if restarted == old {
		t.Fatal("the manager did not restart")
	}
	got := k1WaitRun(t, k, name, k1Terminal, 6*time.Minute)
	k1AssertCandidate(t, k, got, base)
	var again corev1.Pod
	if err := k.client.Get(ctx, types.NamespacedName{Namespace: k1RunsNS, Name: name + "-runner"}, &again); err != nil {
		t.Fatal(err)
	}
	if again.UID != first.UID {
		t.Fatal("the restarted manager created a second runner pod")
	}
	t.Logf("manager %s → %s; run %s reattached and Succeeded on the same pod %s", old, restarted, name, again.UID)
}

// AC-K2-8: on the real cluster the runner and check pods run under the gvisor RuntimeClass by default, and it shows
// inside them: the runner pod's init step and the check container see gVisor's kernel (`uname -r` ends in -gvisor,
// its dmesg); the
// AgentRun and the CheckRun record `status.isolation` gvisor/gvisor and the evidence header states it.
func TestAC_K2_Cluster_8_PodsRunUnderGVisor(t *testing.T) {
	k := k1RealCluster(t)
	k1World(t, k)
	run := k1EndToEnd(t, k)
	if run.Status.Isolation == nil || run.Status.Isolation.Class != "gvisor" || run.Status.Isolation.RuntimeClass != "gvisor" {
		t.Fatalf("run status.isolation = %+v", run.Status.Isolation)
	}
	if !regexp.MustCompile(`kernel \S*gvisor`).MatchString(k1CanaryLog) {
		t.Fatalf("the runner pod's init step does not see gVisor's kernel: %q", k1CanaryLog)
	}
	ctx := context.Background()
	name := k1ClusterName("k2-kernel")
	cr := &factoryv1.CheckRun{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"}, Spec: factoryv1.CheckRunSpec{
		WorkItemRef: factoryv1.LocalRef{Name: "item-1"}, RepositoryRef: factoryv1.LocalRef{Name: "k1-app"}, Check: "which-kernel",
		Commit: run.Status.ExportRef}}
	if err := k.client.Create(ctx, cr); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = k.client.Delete(ctx, cr) })
	deadline := time.Now().Add(4 * time.Minute)
	for cr.Status.Phase != factoryv1.CheckRunSucceeded && cr.Status.Phase != factoryv1.CheckRunFailed {
		if time.Now().After(deadline) {
			t.Fatalf("the kernel check did not finish: %s %s", cr.Status.Phase, cr.Status.Message)
		}
		time.Sleep(time.Second)
		if err := k.client.Get(ctx, client.ObjectKeyFromObject(cr), cr); err != nil {
			t.Fatal(err)
		}
	}
	log := ""
	if cr.Status.Evidence != nil {
		log = cr.Status.Evidence.Log
	}
	t.Logf("check evidence:\n%s", log)
	if cr.Status.Phase != factoryv1.CheckRunSucceeded || !regexp.MustCompile(`kernel=\S*gvisor`).MatchString(log) ||
		!strings.Contains(log, "=== sandbox isolation: gvisor (RuntimeClass gvisor)") {
		t.Fatalf("the check pod did not run under gVisor: %s %q", cr.Status.Phase, cr.Status.Message)
	}
	if cr.Status.Isolation == nil || cr.Status.Isolation.Class != "gvisor" || cr.Status.Isolation.RuntimeClass != "gvisor" {
		t.Fatalf("check status.isolation = %+v", cr.Status.Isolation)
	}
	// config/kind exempts the API-server probe (kindnet does not police node-bound traffic); it must be recorded.
	if !strings.Contains(log, "network canary exempt: apiserver") ||
		len(cr.Status.Isolation.CanaryExempt) != 1 || cr.Status.Isolation.CanaryExempt[0] != "apiserver" {
		t.Fatalf("the kind canary exemption is not recorded: %+v", cr.Status.Isolation)
	}
}

// AC-K2-9: on the real cluster a run whose profile asks for an isolation class the deployment cannot serve (kata, no
// such RuntimeClass mapped) is refused — the AgentRun fails as an infrastructure failure naming the class, and no
// runner pod is created; it is never run under a weaker runtime.
func TestAC_K2_Cluster_9_AbsentClassIsRefused(t *testing.T) {
	k := k1RealCluster(t)
	k1World(t, k)
	name := k1ClusterName("k2-kata")
	k1CreateRunIn(t, k, name, "k2-kata", "", "0000000000000000000000000000000000000000")
	got := k1WaitRun(t, k, name, k1Terminal, 2*time.Minute)
	reason := ""
	for _, c := range got.Status.Conditions {
		if c.Type == "Ready" {
			reason = c.Reason
		}
	}
	if got.Status.Phase != factoryv1.RunFailed || reason != "InfrastructureFailure" || !strings.Contains(got.Status.Message, `isolation class "kata"`) {
		t.Fatalf("an unservable class: %s %s %q", got.Status.Phase, reason, got.Status.Message)
	}
	var pod corev1.Pod
	if err := k.client.Get(context.Background(), types.NamespacedName{Namespace: k1RunsNS, Name: name + "-runner"}, &pod); !apierrors.IsNotFound(err) {
		t.Fatalf("a refused run created a runner pod: %v", err)
	}
	t.Logf("refused: %s", got.Status.Message)
}
