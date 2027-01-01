// Acceptance tests for the M45 deployment, shipped RBAC and real-API behaviours (ADR-0220, amended by ADR-0221): they
// run against a real envtest API server with the shipped CRDs, the shipped RBAC YAML and a running controller-runtime
// manager (no webhook certificates). Registry: acceptance/criteria.yaml (AC-M45-9, AC-M45-11).
package acceptance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	authorizationv1 "k8s.io/api/authorization/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
	"k8s.io/client-go/kubernetes"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/config"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
	"sigs.k8s.io/controller-runtime/pkg/webhook"
	"sigs.k8s.io/yaml"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/auth"
	"github.com/ron96g/beltwise/controlplane/internal/auth/fakeoidc"
	"github.com/ron96g/beltwise/controlplane/internal/collab"
	"github.com/ron96g/beltwise/controlplane/internal/controller"
	"github.com/ron96g/beltwise/controlplane/internal/decide"
	"github.com/ron96g/beltwise/controlplane/internal/feedback"
	"github.com/ron96g/beltwise/controlplane/internal/ownership"
	"github.com/ron96g/beltwise/controlplane/internal/restart"
	runtimepkg "github.com/ron96g/beltwise/controlplane/internal/runtime"
	"github.com/ron96g/beltwise/controlplane/internal/tokens"
	"github.com/ron96g/beltwise/controlplane/internal/transcript"
	"github.com/ron96g/beltwise/controlplane/internal/ui"
)

type testWriter struct{ t *testing.T }

func (w testWriter) Write(p []byte) (int, error) {
	w.t.Log(strings.TrimRight(string(p), "\n"))
	return len(p), nil
}

func yamlDecoder(raw []byte) *utilyaml.YAMLOrJSONDecoder {
	return utilyaml.NewYAMLOrJSONDecoder(bytesReader(raw), 4096)
}

type bytesReaderT struct {
	b []byte
	i int
}

func bytesReader(b []byte) *bytesReaderT { return &bytesReaderT{b: b} }

func (r *bytesReaderT) Read(p []byte) (int, error) {
	if r.i >= len(r.b) {
		return 0, io.EOF
	}
	n := copy(p, r.b[r.i:])
	r.i += n
	return n, nil
}

func (e *m45Env) ownerRef(itemName string) []metav1.OwnerReference {
	var wi factoryv1.WorkItem
	if err := e.client.Get(context.Background(), client.ObjectKey{Namespace: "default", Name: itemName}, &wi); err != nil {
		e.t.Fatal(err)
	}
	return []metav1.OwnerReference{{APIVersion: factoryv1.GroupVersion.String(), Kind: "WorkItem", Name: itemName, UID: wi.UID}}
}

func setArtifactOwner(e *m45Env, a *factoryv1.Artifact, itemName string) {
	var wi factoryv1.WorkItem
	if err := e.client.Get(context.Background(), client.ObjectKey{Namespace: "default", Name: itemName}, &wi); err != nil {
		e.t.Fatal(err)
	}
	a.OwnerReferences = []metav1.OwnerReference{{APIVersion: factoryv1.GroupVersion.String(), Kind: "WorkItem", Name: itemName, UID: wi.UID}}
	a.CreationTimestamp = metav1.Time{}
}

type m45Env struct {
	t             *testing.T
	cfg           *rest.Config
	client        client.Client
	managerClient client.Client
	managerUser   string
	cs            *kubernetes.Clientset
	scheme        *runtime.Scheme
	issuer        *fakeoidc.Issuer
	handler       *ui.Handler
	base          string
	owners        *ownership.Store
	lock          *collab.Mutex
	gates         *decide.Gates
	restart       *restart.Requester
	mgr           ctrl.Manager
	cancel        context.CancelFunc
	env           *envtest.Environment
}

func m45Scheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	s := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	if err := factoryv1.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	return s
}

func applyYAMLFile(t *testing.T, c client.Client, path string, obj client.Object) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := yaml.Unmarshal(raw, obj); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	if err := c.Create(context.Background(), obj); err != nil {
		t.Fatalf("apply %s: %v", path, err)
	}
}

// renderedManagerIdentity derives the manager's ServiceAccount identity from the rendered config/default (namePrefix +
// namespace applied by kustomize; CEL is not rewritten by kustomize) and cross-checks the shipped admission policies
// against it. When a kustomize/kubectl binary is available it renders config/default and uses the rendered
// ServiceAccount name instead of only the base manifests.
func renderedManagerIdentity(t *testing.T) string {
	t.Helper()
	// Render config/default (namePrefix + namespace applied by kustomize; CEL is not rewritten). Rendering is
	// mandatory: the test must assert the deployed identity, never a hand-derived fallback.
	var out []byte
	var renderedWith string
	for _, cand := range []struct {
		bin  string
		args []string
	}{
		{filepath.Join("..", "..", "bin", "kustomize"), []string{"build", filepath.Join("..", "..", "config", "default")}},
		{"kubectl", []string{"kustomize", filepath.Join("..", "..", "config", "default")}},
		{"kustomize", []string{"build", filepath.Join("..", "..", "config", "default")}},
	} {
		path := cand.bin
		if strings.Contains(cand.bin, string(os.PathSeparator)) {
			if _, err := os.Stat(path); err != nil {
				continue
			}
		} else if _, err := exec.LookPath(cand.bin); err != nil {
			continue
		}
		o, err := exec.Command(path, cand.args...).Output()
		if err != nil || len(o) == 0 {
			continue
		}
		out, renderedWith = o, cand.bin
		break
	}
	if len(out) == 0 {
		t.Fatalf("could not render config/default (need bin/kustomize, kubectl or kustomize on PATH); refusing to fall back to base manifests")
	}
	dec := yamlDecoder(out)
	foundSA, foundDeploy, svcNS := "", "", ""
	var policyDocs []map[string]any
	for {
		var doc map[string]any
		if err := dec.Decode(&doc); err != nil {
			break
		}
		if doc == nil {
			continue
		}
		kind, _ := doc["kind"].(string)
		md, _ := doc["metadata"].(map[string]any)
		name, _ := md["name"].(string)
		ns, _ := md["namespace"].(string)
		switch kind {
		case "ServiceAccount":
			if strings.Contains(name, "controller-manager") {
				foundSA, svcNS = name, ns
			}
		case "Deployment":
			if spec, ok := doc["spec"].(map[string]any); ok {
				if tmpl, ok := spec["template"].(map[string]any); ok {
					if ps, ok := tmpl["spec"].(map[string]any); ok {
						if san, ok := ps["serviceAccountName"].(string); ok && san != "" {
							foundDeploy = san
						}
					}
				}
			}
		case "ValidatingAdmissionPolicy":
			policyDocs = append(policyDocs, doc)
		}
	}
	if foundSA == "" || foundDeploy == "" || svcNS == "" {
		t.Fatalf("rendered config/default (via %s) has no manager ServiceAccount/Deployment (sa=%q deploy=%q ns=%q)", renderedWith, foundSA, foundDeploy, svcNS)
	}
	if foundSA != foundDeploy {
		t.Fatalf("rendered Deployment uses ServiceAccount %q but rendered ServiceAccount is %q", foundDeploy, foundSA)
	}
	managerUser := fmt.Sprintf("system:serviceaccount:%s:%s", svcNS, foundSA)
	// The rendered admission policies are the source of truth: every guarded-field policy must recognize the rendered
	// ServiceAccount, and none may name the un-prefixed base name.
	matched := 0
	for _, p := range policyDocs {
		name, _ := p["metadata"].(map[string]any)["name"].(string)
		raw, _ := json.Marshal(p)
		if strings.Contains(string(raw), "controlplane-system:controller-manager'") {
			t.Fatalf("rendered policy %s still names the un-prefixed manager ServiceAccount", name)
		}
		if strings.Contains(string(raw), managerUser) {
			matched++
		}
	}
	if matched < 6 {
		t.Fatalf("rendered config/default (%s): only %d collaboration guard policies name the rendered manager %s (want workitem/approval/clarification update+create policies)", renderedWith, matched, managerUser)
	}
	return managerUser
}

// startM45Env boots envtest with the shipped CRDs and RBAC YAML, installs the shipped roles/bindings, starts a real
// manager with the M45 reconcilers (no webhook certificates) and constructs the UI handler with the real
// K8sAuthorizer (SubjectAccessReview against the running API server).

// m45Provider wraps the done fake so a completed run reports an artifact for each declared output (C29: a run with a
// declared output is incomplete until that output is recorded, ADR-0176/ADR-0178).
type m45Provider struct{ base runtimepkg.Provider }

func (p m45Provider) Create(ctx context.Context, spec runtimepkg.SessionSpec) (runtimepkg.Session, error) {
	s, err := p.base.Create(ctx, spec)
	if err != nil {
		return nil, err
	}
	return &m45Session{Session: s}, nil
}

type m45Session struct{ runtimepkg.Session }

func (s *m45Session) StartRun(ctx context.Context, spec runtimepkg.RunSpec, secrets runtimepkg.Secrets) (runtimepkg.Run, error) {
	r, err := s.Session.StartRun(ctx, spec, secrets)
	if err != nil {
		return nil, err
	}
	return &m45Run{Run: r, outputs: spec.Outputs}, nil
}

type m45Run struct {
	runtimepkg.Run
	outputs []runtimepkg.Output
}

func (r *m45Run) Poll(ctx context.Context) (runtimepkg.RunResult, bool, error) {
	res, done, err := r.Run.Poll(ctx)
	if done && err == nil && len(res.Artifacts) == 0 {
		for _, o := range r.outputs {
			format := o.Format
			if format == "" {
				format = "markdown"
			}
			content := "# " + o.Type + "\n\nok\n"
			if format == "json" {
				content = `{"ok":true}`
			}
			res.Artifacts = append(res.Artifacts, runtimepkg.Artifact{Type: o.Type, Format: format, Content: content})
		}
	}
	return res, done, err
}

func startM45Env(t *testing.T) *m45Env {
	t.Helper()
	scheme := m45Scheme(t)
	env := &envtest.Environment{
		CRDDirectoryPaths:     []string{filepath.Join("..", "..", "config", "crd", "bases")},
		ErrorIfCRDPathMissing: true,
	}
	env.ControlPlane.GetAPIServer().Configure().Set("authorization-mode", "RBAC")
	cfg, err := env.Start()
	if err != nil {
		t.Fatalf("envtest start: %v", err)
	}
	c, err := client.New(cfg, client.Options{Scheme: scheme})
	if err != nil {
		t.Fatal(err)
	}
	cs, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	e := &m45Env{t: t, cfg: cfg, client: c, cs: cs, scheme: scheme, env: env}
	e.managerUser = renderedManagerIdentity(t)
	managerCfg := rest.CopyConfig(cfg)
	managerCfg.Impersonate = rest.ImpersonationConfig{UserName: e.managerUser}
	managerClient, err := client.New(managerCfg, client.Options{Scheme: scheme})
	if err != nil {
		t.Fatal(err)
	}
	e.managerClient = managerClient
	t.Cleanup(func() {
		if e.cancel != nil {
			e.cancel()
		}
		_ = env.Stop()
	})
	// Apply the SHIPPED ValidatingAdmissionPolicies for the guarded human-written fields: the API server validates
	// their CEL and enforces them on direct API writes, proving they work in a cluster.
	raw, err := os.ReadFile(filepath.Join("..", "..", "config", "admission", "collaboration-fields.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, doc := range strings.Split(string(raw), "\n---") {
		doc = strings.TrimSpace(doc)
		if doc == "" || (strings.HasPrefix(doc, "#") && !strings.Contains(doc, "apiVersion:")) {
			continue
		}
		var m map[string]any
		if err := yaml.Unmarshal([]byte(doc), &m); err != nil || len(m) == 0 {
			continue
		}
		u := &unstructured.Unstructured{Object: m}
		if err := c.Create(context.Background(), u); err != nil {
			t.Fatalf("apply shipped admission policy collaboration-fields.yaml: %v", err)
		}
	}
	// Apply the SHIPPED RBAC YAML: the viewer and operator ClusterRoles and the manager role.
	applyYAMLFile(t, c, filepath.Join("..", "..", "config", "rbac", "factory_viewer_role.yaml"), &rbacv1.ClusterRole{})
	applyYAMLFile(t, c, filepath.Join("..", "..", "config", "rbac", "factory_operator_role.yaml"), &rbacv1.ClusterRole{})
	applyYAMLFile(t, c, filepath.Join("..", "..", "config", "rbac", "role.yaml"), &rbacv1.ClusterRole{})
	for user, role := range map[string]string{"viewer": "factory-viewer", "operator": "factory-operator"} {
		rb := &rbacv1.RoleBinding{
			ObjectMeta: metav1.ObjectMeta{Name: "m45-" + user, Namespace: "default"},
			Subjects:   []rbacv1.Subject{{Kind: rbacv1.UserKind, APIGroup: rbacv1.GroupName, Name: user}},
			RoleRef:    rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: role},
		}
		if err := c.Create(context.Background(), rb); err != nil {
			t.Fatalf("bind %s: %v", user, err)
		}
		// The internal role is the Kubernetes RBAC group a SubjectAccessReview checks (ADR-0223): a mapped role
		// authorizes routes; a raw IdP group name is never sent.
		grb := &rbacv1.RoleBinding{
			ObjectMeta: metav1.ObjectMeta{Name: "m45-group-" + user, Namespace: "default"},
			Subjects:   []rbacv1.Subject{{Kind: rbacv1.GroupKind, APIGroup: rbacv1.GroupName, Name: user}},
			RoleRef:    rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: role},
		}
		if err := c.Create(context.Background(), grb); err != nil {
			t.Fatalf("bind group %s: %v", user, err)
		}
	}
	if err := c.Create(context.Background(), &rbacv1.ClusterRoleBinding{
		ObjectMeta: metav1.ObjectMeta{Name: "m45-manager"},
		Subjects:   []rbacv1.Subject{{Kind: rbacv1.UserKind, APIGroup: rbacv1.GroupName, Name: e.managerUser}},
		RoleRef:    rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: "manager-role"},
	}); err != nil {
		t.Fatalf("bind manager: %v", err)
	}
	// Artifact types for the workflow's declared outputs (C29 strict output recording).
	for _, typ := range []string{"implementation-plan", "domain-model"} {
		at := &factoryv1.ArtifactType{
			ObjectMeta: metav1.ObjectMeta{Name: typ, Namespace: "default"},
			Spec:       factoryv1.ArtifactTypeSpec{Format: "markdown"},
		}
		if err := c.Create(context.Background(), at); err != nil {
			t.Fatalf("apply ArtifactType %s: %v", typ, err)
		}
	}
	// A free port for the default webhook server: main.go passes one and never registers a webhook, so the manager must
	// start without certificates or a ValidatingWebhookConfiguration.
	ln, err := netListenLocal()
	if err != nil {
		t.Fatal(err)
	}
	mgr, err := ctrl.NewManager(managerCfg, ctrl.Options{
		Scheme:                 scheme,
		Metrics:                metricsserver.Options{BindAddress: "0"},
		HealthProbeBindAddress: "0",
		WebhookServer:          webhook.NewServer(webhook.Options{Host: "127.0.0.1", Port: ln}),
		LeaderElection:         false,
		Controller:             config.Controller{SkipNameValidation: ptr.To(true)},
	})
	if err != nil {
		t.Fatalf("manager: %v", err)
	}
	e.mgr = mgr
	e.lock = &collab.Mutex{}
	leases := &collab.LeaseLocker{Client: c}
	e.owners = &ownership.Store{Client: managerClient, Reader: managerClient, Lock: e.lock, Leases: leases}
	e.gates = &decide.Gates{Client: managerClient, Lock: e.lock}
	e.restart = &restart.Requester{Client: managerClient, Lock: e.lock}
	dp := m45Provider{base: doneFake()}
	if err := (&controller.WorkItemReconciler{Client: mgr.GetClient(), Scheme: scheme,
		Events: mgr.GetEventRecorderFor("workitem")}).SetupWithManager(mgr); err != nil {
		t.Fatal(err)
	}
	if err := (&controller.AgentRunReconciler{Client: mgr.GetClient(), Scheme: scheme, Provider: dp,
		ArtifactTypes: artifactResolver(c), Outputs: mgr.GetAPIReader(), Events: mgr.GetEventRecorderFor("agentrun")}).SetupWithManager(mgr); err != nil {
		t.Fatal(err)
	}
	if err := (&controller.ApprovalReconciler{Client: mgr.GetClient(), Scheme: scheme, Lock: e.lock}).SetupWithManager(mgr); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	e.cancel = cancel
	startErr := make(chan error, 1)
	go func() { startErr <- mgr.Start(ctx) }()
	syncCtx, syncCancel := context.WithTimeout(ctx, 20*time.Second)
	defer syncCancel()
	synced := make(chan bool, 1)
	go func() { synced <- mgr.GetCache().WaitForCacheSync(syncCtx) }()
	select {
	case err := <-startErr:
		t.Fatalf("the manager exited at startup (no webhook certificates): %v", err)
	case ok := <-synced:
		if !ok {
			t.Fatalf("manager cache did not sync")
		}
	case <-time.After(20 * time.Second):
		t.Fatalf("manager did not start within 20s")
	}
	// The UI listener with the real OIDC verifier, the RoleMapping resolver (reading the API server directly) and the
	// real SubjectAccessReview authorizer (ADR-0220 §1, ADR-0223).
	issuer := fakeoidc.New(m45ClientID)
	t.Cleanup(issuer.Close)
	e.issuer = issuer
	if err := c.Create(context.Background(), m45RoleMapping(issuer.URL())); err != nil {
		t.Fatalf("apply RoleMapping: %v", err)
	}
	h := &ui.Handler{
		Client: managerClient, Recorder: transcript.NewMemory(), Namespace: "default",
		Authenticated: true, Authenticator: mappedAuthenticator(issuer.URL(), c),
		Authorizer: &auth.K8sAuthorizer{Reviews: cs.AuthorizationV1().SubjectAccessReviews()},
		Owners:     e.owners, Decider: e.gates, Answerer: e.gates,
		Feedback: &feedback.Submitter{Client: managerClient, Decider: e.gates, Restarter: e.restart},
		Restart:  e.restart, Tokens: tokens.NewIssuer(),
	}
	e.handler = h
	e.base = uiServer(t, h)
	return e
}

func netListenLocal() (int, error) {
	// Let the OS pick a free port, then release it for the manager's webhook server.
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	port := l.Addr().(*net.TCPAddr).Port
	_ = l.Close()
	return port, nil
}

// token issues a valid OIDC token for a human identity (groups are the token's roles).
func (e *m45Env) token(sub string, groups ...string) string {
	e.t.Helper()
	tok, err := e.issuer.IssueToken(fakeoidc.Claims{Subject: sub, Email: sub + "@example.com", Name: sub, Groups: groups})
	if err != nil {
		e.t.Fatal(err)
	}
	return tok
}

func (e *m45Env) post(path, token string, body any) (int, []byte) {
	e.t.Helper()
	raw := ""
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			e.t.Fatal(err)
		}
		raw = string(b)
	}
	req, err := http.NewRequest(http.MethodPost, e.base+path, strings.NewReader(raw))
	if err != nil {
		e.t.Fatal(err)
	}
	if raw != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, out
}

func (e *m45Env) get(path, token string) (int, []byte) {
	e.t.Helper()
	req, err := http.NewRequest(http.MethodGet, e.base+path, nil)
	if err != nil {
		e.t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, out
}

// sar asks the real API server (shipped RBAC) whether user may verb resource in namespace.
func (e *m45Env) sar(user, ns, verb, resource string) bool {
	e.t.Helper()
	out, err := e.cs.AuthorizationV1().SubjectAccessReviews().Create(context.Background(), &authorizationv1.SubjectAccessReview{
		Spec: authorizationv1.SubjectAccessReviewSpec{
			User: user,
			ResourceAttributes: &authorizationv1.ResourceAttributes{
				Namespace: ns, Verb: verb, Group: "factory.ai-dlc.io", Resource: resource,
			},
		},
	}, metav1.CreateOptions{})
	if err != nil {
		e.t.Fatalf("SAR: %v", err)
	}
	return out.Status.Allowed
}

// waitItem polls until stop holds or the timeout expires.
func (e *m45Env) waitItem(name string, timeout time.Duration, stop func(*factoryv1.WorkItem) bool) *factoryv1.WorkItem {
	e.t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		var wi factoryv1.WorkItem
		if err := e.client.Get(context.Background(), client.ObjectKey{Namespace: "default", Name: name}, &wi); err == nil {
			if stop(&wi) {
				return &wi
			}
		}
		if time.Now().After(deadline) {
			_ = e.client.Get(context.Background(), client.ObjectKey{Namespace: "default", Name: name}, &wi)
			e.t.Fatalf("item %s did not converge: %+v", name, wi.Status)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func (e *m45Env) waitFor(what string, timeout time.Duration, fn func() bool) {
	e.t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		if fn() {
			return
		}
		if time.Now().After(deadline) {
			e.t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// multiStepWorkflow mirrors factory-plan's shape: a multi-step plan stage (produce-plan then review-plan), a design
// stage producing domain-model, a human-approval gate, and an implement build stage.
func multiStepWorkflow(name string) *factoryv1.Workflow {
	return workflowOf(name,
		stage("plan", func(s *factoryv1.StageSpec) {
			s.Steps = []factoryv1.StageStepSpec{
				{Name: "produce-plan", AgentRef: &factoryv1.LocalRef{Name: "planner"}, Outputs: []string{"implementation-plan"}},
				{Name: "review-plan", AgentRef: &factoryv1.LocalRef{Name: "planner"}, Inputs: []string{"implementation-plan"}},
			}
		}),
		stage("design", func(s *factoryv1.StageSpec) {
			s.Steps = []factoryv1.StageStepSpec{
				{Name: "domain-model", AgentRef: &factoryv1.LocalRef{Name: "architect"}, Outputs: []string{"domain-model"}},
			}
		}),
		stage("review", func(s *factoryv1.StageSpec) {
			s.Gate = &factoryv1.GateSpec{
				Type:      "human-approval",
				Approvers: []factoryv1.ApproverSpec{{Role: "tech-lead"}},
				Routes:    map[string]factoryv1.GateRoute{"approve": {Next: "build"}},
				OnReject:  &factoryv1.GateRoute{Next: "plan"},
			}
		}),
		stage("build", func(s *factoryv1.StageSpec) {
			s.Steps = []factoryv1.StageStepSpec{{Name: "implement", AgentRef: &factoryv1.LocalRef{Name: "developer"}}}
		}),
	)
}

// AC-M45-9: the manager starts without webhook certificates (no controller-runtime webhook server is registered), the
// shipped RBAC YAML matches the console's authorization (viewer may read and use explanations/discussions but cannot
// write items, confirm findings or claim ownership; the operator may write items and gates; the manager role may
// update WorkItems and create feedbacks), the shipped fail-closed admission policies guard the human-written fields,
// and the resource browser authorizes `feedback` as `feedbacks`.
func TestAC_M45_9_DeploymentAndShippedRBAC(t *testing.T) {
	e := startM45Env(t)
	if err := e.client.Create(context.Background(), workflowOf("walk", stage("a"), stage("b"))); err != nil {
		t.Fatal(err)
	}
	// The legitimate writer is the rendered manager ServiceAccount of config/default (see renderedManagerIdentity):
	// the envtest manager and the UI listener already run as it; this client is the same identity for direct checks.
	mgrClient := e.managerClient
	// Shipped viewer role.
	if !e.sar("viewer", "default", "get", "workitems") || !e.sar("viewer", "default", "list", "workitems") {
		t.Fatalf("viewer should read workitems")
	}
	if e.sar("viewer", "default", "create", "workitems") || e.sar("viewer", "default", "update", "workitems") {
		t.Fatalf("viewer must not write workitems")
	}
	if !e.sar("viewer", "default", "create", "explanations") || !e.sar("viewer", "default", "update", "explanations") {
		t.Fatalf("viewer must be able to create and answer explanations")
	}
	if !e.sar("viewer", "default", "create", "discussions") || !e.sar("viewer", "default", "update", "discussions") {
		t.Fatalf("viewer must be able to use discussion turns")
	}
	if !e.sar("viewer", "default", "get", "feedbacks") {
		t.Fatalf("viewer must read feedbacks")
	}
	// RoleMapping is a readable definition declaration (ADR-0223): viewer and operator read it; neither may write it.
	if !e.sar("viewer", "default", "get", "rolemappings") || !e.sar("viewer", "default", "list", "rolemappings") {
		t.Fatalf("viewer must read rolemappings")
	}
	if e.sar("viewer", "default", "create", "rolemappings") || e.sar("viewer", "default", "update", "rolemappings") {
		t.Fatalf("viewer must not write rolemappings")
	}
	// Shipped operator role.
	if !e.sar("operator", "default", "create", "workitems") || !e.sar("operator", "default", "update", "workitems") ||
		!e.sar("operator", "default", "update", "approvals") {
		t.Fatalf("operator should write workitems and approvals")
	}
	if !e.sar("operator", "default", "get", "rolemappings") || !e.sar("operator", "default", "list", "rolemappings") {
		t.Fatalf("operator must read rolemappings")
	}
	if e.sar("operator", "default", "create", "rolemappings") || e.sar("operator", "default", "update", "rolemappings") {
		t.Fatalf("operator must not write rolemappings")
	}
	// The generated manager role can write the resources it owns (the rendered config/default ServiceAccount).
	manager := e.managerUser
	if !e.sar(manager, "default", "update", "workitems") || !e.sar(manager, "default", "create", "feedbacks") {
		t.Fatalf("the manager role cannot write workitems/feedbacks")
	}

	// A manual item and the console's authorization with the REAL SubjectAccessReview.
	var created ui.ItemSummary
	if code, out := e.post("/api/v1/workitems", e.token("operator", "sso-operators"), map[string]any{"title": "RBAC item", "workflowRef": "walk"}); code != 201 {
		t.Fatalf("create item = %d: %s", code, out)
	} else {
		_ = json.Unmarshal(out, &created)
	}
	if code, _ := e.post("/api/v1/workitems/"+created.Name+"/owner", e.token("viewer", "sso-viewers"), map[string]any{"action": "claim"}); code != 403 {
		t.Fatalf("viewer owner claim = %d, want 403", code)
	}
	// A manual item defaults to its authenticated creator (operator); an unassigned (synced/existing) item is claimed.
	if created.Owner == nil || created.Owner.Subject != "operator" || created.Owner.Email != "operator@example.com" {
		t.Fatalf("creator default owner = %+v", created.Owner)
	}
	unassigned := &factoryv1.WorkItem{
		ObjectMeta: metav1.ObjectMeta{Name: "rbac-unassigned", Namespace: "default"},
		Spec:       factoryv1.WorkItemSpec{Title: "Unassigned", SourceRef: factoryv1.LocalRef{Name: "github"}},
	}
	if err := e.client.Create(context.Background(), unassigned); err != nil {
		t.Fatal(err)
	}
	if code, out := e.post("/api/v1/workitems/rbac-unassigned/owner", e.token("operator", "sso-operators"), map[string]any{"action": "claim"}); code != 200 {
		t.Fatalf("operator claim = %d: %s, want 200", code, out)
	}
	// A direct API write by an operator role cannot forge owner/restart or a gate decision: the shipped admission
	// policies deny it, while the manager service account (the UI listener) may write those fields.
	opCfg := rest.CopyConfig(e.cfg)
	opCfg.Impersonate = rest.ImpersonationConfig{UserName: "operator"}
	opClient, err := client.New(opCfg, client.Options{Scheme: e.scheme})
	if err != nil {
		t.Fatal(err)
	}
	deniedUpdate(t, "UI listener", func() error {
		var claimed factoryv1.WorkItem
		if err := e.client.Get(context.Background(), client.ObjectKey{Namespace: "default", Name: "rbac-unassigned"}, &claimed); err != nil {
			return err
		}
		forge := claimed.DeepCopy()
		forge.Spec.Owner = &factoryv1.PrincipalSnapshot{Issuer: e.issuer.URL(), Subject: "viewer", Email: "viewer@example.com"}
		return opClient.Update(context.Background(), forge)
	})
	approvalGuard := &factoryv1.Approval{
		ObjectMeta: metav1.ObjectMeta{Name: "guard-approval", Namespace: "default"},
		Spec: factoryv1.ApprovalSpec{
			WorkItemRef: factoryv1.LocalRef{Name: "rbac-unassigned"}, Stage: "review", GateType: "human-approval",
		},
	}
	if err := e.client.Create(context.Background(), approvalGuard); err != nil {
		t.Fatal(err)
	}
	var liveApproval factoryv1.Approval
	_ = e.client.Get(context.Background(), client.ObjectKey{Namespace: "default", Name: "guard-approval"}, &liveApproval)
	// A title-only operator edit (guarded fields unchanged) is allowed: the guard compares fields, not the whole object.
	allowedUpdate(t, func() error {
		var titleCur factoryv1.WorkItem
		if err := e.client.Get(context.Background(), client.ObjectKey{Namespace: "default", Name: "rbac-unassigned"}, &titleCur); err != nil {
			return err
		}
		titleEdit := titleCur.DeepCopy()
		titleEdit.Spec.Title = "Renamed by operator"
		return opClient.Update(context.Background(), titleEdit)
	})
	// Forging the restart alone or together with the owner is denied too (variant rule must not be inverted).
	deniedUpdate(t, "UI listener", func() error {
		var cur factoryv1.WorkItem
		if err := e.client.Get(context.Background(), client.ObjectKey{Namespace: "default", Name: "rbac-unassigned"}, &cur); err != nil {
			return err
		}
		forged := cur.DeepCopy()
		forged.Spec.Restart = &factoryv1.RestartRequest{ID: "forged-restart", Stage: "plan"}
		return opClient.Update(context.Background(), forged)
	})
	deniedUpdate(t, "UI listener", func() error {
		var cur factoryv1.WorkItem
		if err := e.client.Get(context.Background(), client.ObjectKey{Namespace: "default", Name: "rbac-unassigned"}, &cur); err != nil {
			return err
		}
		forged := cur.DeepCopy()
		forged.Spec.Owner = &factoryv1.PrincipalSnapshot{Issuer: e.issuer.URL(), Subject: "viewer", Email: "viewer@example.com"}
		forged.Spec.Restart = &factoryv1.RestartRequest{ID: "forged-restart-2", Stage: "plan"}
		return opClient.Update(context.Background(), forged)
	})
	// A direct reason-only edit of an existing restart is guarded consistently.
	restartReasonItem := &factoryv1.WorkItem{
		ObjectMeta: metav1.ObjectMeta{Name: "restart-reason-item", Namespace: "default"},
		Spec: factoryv1.WorkItemSpec{Title: "Reason", SourceRef: factoryv1.LocalRef{Name: "manual"},
			Restart: &factoryv1.RestartRequest{ID: "admin-restart", Stage: "plan", Reason: "orig"}},
	}
	if err := e.client.Create(context.Background(), restartReasonItem); err != nil {
		t.Fatalf("admin break-glass create with restart was refused: %v", err)
	}
	allowedUpdate(t, func() error {
		var cur factoryv1.WorkItem
		if err := e.client.Get(context.Background(), client.ObjectKey{Namespace: "default", Name: "restart-reason-item"}, &cur); err != nil {
			return err
		}
		edit := cur.DeepCopy()
		edit.Spec.Title = "Reason renamed"
		return opClient.Update(context.Background(), edit)
	})
	deniedUpdate(t, "UI listener", func() error {
		var cur factoryv1.WorkItem
		if err := e.client.Get(context.Background(), client.ObjectKey{Namespace: "default", Name: "restart-reason-item"}, &cur); err != nil {
			return err
		}
		edit := cur.DeepCopy()
		edit.Spec.Restart.Reason = "forged reason"
		return opClient.Update(context.Background(), edit)
	})
	// CREATE guards: an operator cannot create a WorkItem with a pre-set owner/restart, a pre-decided Approval, or a
	// pre-answered Clarification; a plain operator create (no guarded fields) is allowed.
	createdByOp := &factoryv1.WorkItem{
		ObjectMeta: metav1.ObjectMeta{Name: "op-created", Namespace: "default"},
		Spec:       factoryv1.WorkItemSpec{Title: "Created directly", SourceRef: factoryv1.LocalRef{Name: "manual"}},
	}
	if err := opClient.Create(context.Background(), createdByOp); err != nil {
		t.Fatalf("an operator's plain WorkItem create was refused: %v", err)
	}
	preOwned := createdByOp.DeepCopy()
	preOwned.Name = "op-owned"
	preOwned.Spec.Owner = &factoryv1.PrincipalSnapshot{Issuer: e.issuer.URL(), Subject: "viewer"}
	if err := opClient.Create(context.Background(), preOwned); err == nil || !strings.Contains(err.Error(), "must not pre-set spec.owner or spec.restart") {
		t.Fatalf("pre-owned WorkItem create = %v, want the create-guard denial", err)
	}
	preRestart := createdByOp.DeepCopy()
	preRestart.Name = "op-restarted"
	preRestart.Spec.Restart = &factoryv1.RestartRequest{ID: "pre", Stage: "plan"}
	if err := opClient.Create(context.Background(), preRestart); err == nil || !strings.Contains(err.Error(), "must not pre-set spec.owner or spec.restart") {
		t.Fatalf("pre-restarted WorkItem create = %v, want the create-guard denial", err)
	}
	preApproved := &factoryv1.Approval{
		ObjectMeta: metav1.ObjectMeta{Name: "op-approved", Namespace: "default"},
		Spec: factoryv1.ApprovalSpec{
			WorkItemRef: factoryv1.LocalRef{Name: "op-created"}, Stage: "review", GateType: "human-approval",
			Decision: "approve", DecidedBy: "operator",
		},
	}
	if err := opClient.Create(context.Background(), preApproved); err == nil || !strings.Contains(err.Error(), "must not be pre-decided") {
		t.Fatalf("pre-decided Approval create = %v, want the create-guard denial", err)
	}
	var approvalErr error
	for attempt := 0; attempt < 8; attempt++ {
		var cur factoryv1.Approval
		if err := e.client.Get(context.Background(), client.ObjectKey{Namespace: "default", Name: "guard-approval"}, &cur); err != nil {
			t.Fatal(err)
		}
		forgedApproval := cur.DeepCopy()
		forgedApproval.Spec.Decision = "approve"
		forgedApproval.Spec.DecidedBy = "operator"
		if approvalErr = opClient.Update(context.Background(), forgedApproval); approvalErr == nil {
			t.Fatalf("an operator forged an Approval decision through a direct API write")
		}
		if strings.Contains(approvalErr.Error(), "Approval.spec.decision/decidedBy/comment/checkedCriteria are written only through the console") {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if approvalErr == nil || !strings.Contains(approvalErr.Error(), "Approval.spec.decision/decidedBy/comment/checkedCriteria are written only through the console") {
		t.Fatalf("operator Approval decision forgery = %v, want the policy's message", approvalErr)
	}
	// Clarification answer guard (update and create).
	clar := &factoryv1.Clarification{
		ObjectMeta: metav1.ObjectMeta{Name: "guard-clarification", Namespace: "default"},
		Spec: factoryv1.ClarificationSpec{
			WorkItemRef: factoryv1.LocalRef{Name: "op-created"}, Stage: "plan", Questions: []string{"Which repo?"},
		},
	}
	if err := e.client.Create(context.Background(), clar); err != nil {
		t.Fatal(err)
	}
	var liveClar factoryv1.Clarification
	_ = e.client.Get(context.Background(), client.ObjectKey{Namespace: "default", Name: "guard-clarification"}, &liveClar)
	forgedClar := liveClar.DeepCopy()
	forgedClar.Spec.Answers = []string{"attacker answer"}
	forgedClar.Spec.AnsweredBy = "operator"
	deniedUpdate(t, "Clarification.spec.answers/answeredBy/decisionAnswers are written only through the console", func() error {
		var cur factoryv1.Clarification
		if err := e.client.Get(context.Background(), client.ObjectKey{Namespace: "default", Name: "guard-clarification"}, &cur); err != nil {
			return err
		}
		forged := cur.DeepCopy()
		forged.Spec.Answers = []string{"attacker answer"}
		forged.Spec.AnsweredBy = "operator"
		return opClient.Update(context.Background(), forged)
	})
	preAnsweredClar := &factoryv1.Clarification{
		ObjectMeta: metav1.ObjectMeta{Name: "op-clarification", Namespace: "default"},
		Spec: factoryv1.ClarificationSpec{
			WorkItemRef: factoryv1.LocalRef{Name: "op-created"}, Stage: "plan", Questions: []string{"Q?"},
			Answers: []string{"pre-answered"}, AnsweredBy: "operator",
		},
	}
	if err := opClient.Create(context.Background(), preAnsweredClar); err == nil || !strings.Contains(err.Error(), "must not be pre-answered") {
		t.Fatalf("pre-answered Clarification create = %v, want the create-guard denial", err)
	}
	// The deployed manager ServiceAccount may perform legitimate guarded writes (owner/restart/decisions).
	var live2 factoryv1.WorkItem
	_ = e.client.Get(context.Background(), client.ObjectKey{Namespace: "default", Name: "rbac-unassigned"}, &live2)
	legit := live2.DeepCopy()
	legit.Spec.Owner = &factoryv1.PrincipalSnapshot{Issuer: e.issuer.URL(), Subject: "viewer", Email: "viewer@example.com"}
	if err := mgrClient.Update(context.Background(), legit); err != nil {
		t.Fatalf("the manager service account's legitimate owner write was denied: %v", err)
	}
	// The UI listener (manager client) claimed/decided/restarted through the entire test suite as the rendered manager
	// identity; assert the policy names that exact identity.
	pol, _ := os.ReadFile(filepath.Join("..", "..", "config", "admission", "collaboration-fields.yaml"))
	if !strings.Contains(string(pol), e.managerUser) {
		t.Fatalf("guard policy does not match the rendered manager SA %s", e.managerUser)
	}
	// Confirming a discussion finding changes the posted review: a viewer is refused by SAR (403), while the operator
	// passes SAR and reaches the handler (404: no such discussion).
	if code, _ := e.post("/api/v1/discussions/x/proposals/p/confirm", e.token("viewer", "sso-viewers"), map[string]any{}); code != 403 {
		t.Fatalf("viewer finding confirm = %d, want 403", code)
	}
	if code, _ := e.post("/api/v1/discussions/x/proposals/p/confirm", e.token("operator", "sso-operators"), map[string]any{}); code == 403 {
		t.Fatalf("operator finding confirm was refused by SAR")
	}
	// The resource browser authorizes `feedback` as the CRD resource `feedbacks` (a viewer has feedbacks get/list).
	if code, out := e.get("/api/v1/resources/feedback", e.token("viewer", "sso-viewers")); code != 200 {
		t.Fatalf("viewer resource browser feedback = %d: %s", code, out)
	}
	// A machine (system:) identity is refused before authorization.
	if code, _ := e.get("/api/v1/workitems", e.token("system:serviceaccount:x:y")); code != 403 {
		t.Fatalf("system principal = %d, want 403", code)
	}
}

// AC-M45-11: guard and authorization hardening: ownership commands are idempotent by request id and optimistic-locked
// with concurrent transfers serialized (only one wins under the shared lock and optimistic locking; the per-item Lease
// exclusion is proven in internal/collab/lease_test.go); inline feedback's gate-reject path enforces the gate's
// approver roles; a system identity is refused before authorization.
func TestAC_M45_11_GuardsAndCollaborationHardening(t *testing.T) {
	e := startM45Env(t)
	wf := multiStepWorkflow("gate-m45")
	if err := e.client.Create(context.Background(), wf); err != nil {
		t.Fatal(err)
	}
	item := &factoryv1.WorkItem{
		ObjectMeta: metav1.ObjectMeta{Name: "guard-item", Namespace: "default"},
		Spec: factoryv1.WorkItemSpec{Title: "Guard item", SourceRef: factoryv1.LocalRef{Name: "manual"},
			WorkflowRef: &factoryv1.LocalRef{Name: wf.Name}, Revision: "rev-1"},
	}
	if err := e.client.Create(context.Background(), item); err != nil {
		t.Fatal(err)
	}
	e.waitItem("guard-item", 20*time.Second, func(i *factoryv1.WorkItem) bool {
		return i.Status.Stage == "review" && i.Status.Phase == factoryv1.WorkItemPhase("AwaitingApproval")
	})
	art := planArtifactOf("guard-item", "guard-item-plan-r1-implementation-plan", "plan", `{"plan":1}`)
	art.UID = ""
	setArtifactOwner(e, art, "guard-item")
	if err := e.client.Create(context.Background(), art); err != nil {
		t.Fatal(err)
	}

	op := e.token("operator", "sso-operators")
	dev := e.token("operator", "sso-operators", "sso-developers") // operator RBAC, but no tech-lead approver role
	lead := e.token("operator", "sso-operators", "sso-tech-leads")
	// Owner request idempotency: replay returns 200 and keeps the same owner.
	if code, out := e.post("/api/v1/workitems/guard-item/owner", op, map[string]any{"action": "claim", "requestId": "claim-1"}); code != 200 {
		t.Fatalf("claim = %d: %s", code, out)
	}
	if code, out := e.post("/api/v1/workitems/guard-item/owner", op, map[string]any{"action": "claim", "requestId": "claim-1"}); code != 200 {
		t.Fatalf("claim replay = %d: %s", code, out)
	}
	// Wait for the claim's audit write to settle so the resourceVersion used below is not racy with the controller.
	e.waitFor("claim audited", 10*time.Second, func() bool {
		var got factoryv1.WorkItem
		if err := e.client.Get(context.Background(), client.ObjectKey{Namespace: "default", Name: "guard-item"}, &got); err != nil {
			return false
		}
		return len(got.Status.OwnerHistory) == 1 && got.Annotations[ownership.AuditAnnotation] == ""
	})
	// Concurrent transfers with the same expected resourceVersion serialize under the shared lock and optimistic
	// locking: exactly one wins and the other is refused with a conflict, leaving one owner. Retry if a controller
	// status write bumped the version between reading it and the transfers (neither would commit in that case).
	actor := auth.Principal{Issuer: e.issuer.URL(), Subject: "operator", Email: "operator@example.com"}
	won, lost := 0, 0
	for attempt := 0; attempt < 20 && won == 0 && lost <= 2; attempt++ {
		var cur factoryv1.WorkItem
		if err := e.client.Get(context.Background(), client.ObjectKey{Namespace: "default", Name: "guard-item"}, &cur); err != nil {
			t.Fatal(err)
		}
		rv := cur.ResourceVersion
		results := make(chan error, 2)
		go func() {
			_, err := e.owners.Change(context.Background(), "default", "guard-item", ownership.Command{
				Action: "transfer", Target: &factoryv1.PrincipalSnapshot{Issuer: e.issuer.URL(), Subject: "bob", Email: "bob@example.com"},
				ResourceVersion: rv, Actor: actor})
			results <- err
		}()
		go func() {
			_, err := e.owners.Change(context.Background(), "default", "guard-item", ownership.Command{
				Action: "transfer", Target: &factoryv1.PrincipalSnapshot{Issuer: e.issuer.URL(), Subject: "carol", Email: "carol@example.com"},
				ResourceVersion: rv, Actor: actor})
			results <- err
		}()
		won, lost = 0, 0
		for i := 0; i < 2; i++ {
			switch err := <-results; {
			case err == nil:
				won++
			case errors.Is(err, collab.ErrConflict):
				lost++
			default:
				t.Fatalf("concurrent transfer returned an unexpected error: %v", err)
			}
		}
		if won == 0 && lost == 2 {
			time.Sleep(100 * time.Millisecond)
		}
	}
	if won != 1 || lost != 1 {
		t.Fatalf("concurrent transfers: %d succeeded, %d conflicted; want one winner, one conflict", won, lost)
	}
	var after factoryv1.WorkItem
	if err := e.client.Get(context.Background(), client.ObjectKey{Namespace: "default", Name: "guard-item"}, &after); err != nil {
		t.Fatal(err)
	}
	if after.Spec.Owner == nil || (after.Spec.Owner.Subject != "bob" && after.Spec.Owner.Subject != "carol") {
		t.Fatalf("owner after concurrent transfers = %+v", after.Spec.Owner)
	}
	e.waitFor("owner history recorded", 10*time.Second, func() bool {
		var got factoryv1.WorkItem
		if err := e.client.Get(context.Background(), client.ObjectKey{Namespace: "default", Name: "guard-item"}, &got); err != nil {
			return false
		}
		return len(got.Status.OwnerHistory) == 2
	})

	// Inline feedback's gate-reject path enforces the gate's approver roles: a draft note on the plan artifact submitted
	// by an operator without tech-lead is refused (403), and the draft stays unmarked; with tech-lead it rejects.
	mkDraft := &factoryv1.Feedback{
		ObjectMeta: metav1.ObjectMeta{Name: "guard-item-draft-fb", Namespace: "default", OwnerReferences: e.ownerRef("guard-item")},
		Spec: factoryv1.FeedbackSpec{
			WorkItemRef: factoryv1.LocalRef{Name: "guard-item"},
			TargetRef:   factoryv1.LocalRef{Name: art.Name},
			ProducedBy:  factoryv1.FeedbackProducer{Stage: "plan", Step: "produce-plan"},
			Comment:     "Draft inline note", Submitted: false,
		},
	}
	if err := e.client.Create(context.Background(), mkDraft); err != nil {
		t.Fatal(err)
	}
	if code, out := e.post("/api/v1/workitems/guard-item/feedback/submit", dev, map[string]any{}); code != 403 {
		t.Fatalf("inline submit reject without approver role = %d: %s, want 403", code, out)
	}
	var stillDraft factoryv1.Feedback
	_ = e.client.Get(context.Background(), client.ObjectKey{Namespace: "default", Name: mkDraft.Name}, &stillDraft)
	if stillDraft.Spec.Submitted {
		t.Fatalf("a refused inline-feedback submit left the draft marked submitted")
	}
	if code, out := e.post("/api/v1/workitems/guard-item/feedback/submit", lead, map[string]any{}); code != 200 {
		t.Fatalf("inline submit reject with approver role = %d: %s", code, out)
	}

	// A machine (system:) identity is refused before authorization.
	if code, _ := e.get("/api/v1/workitems", e.token("system:serviceaccount:x:y")); code != 403 {
		t.Fatalf("system principal = %d, want 403", code)
	}
}

// deniedUpdate retries a write that must be refused by the admission policy until it gets the policy's message
// (retrying around concurrent controller status writes), and fails if the write ever succeeds or the message is
// something else.
func deniedUpdate(t *testing.T, want string, attempt func() error) {
	t.Helper()
	var last error
	for i := 0; i < 12; i++ {
		err := attempt()
		if err == nil {
			t.Fatalf("forgery was accepted; want denial containing %q", want)
		}
		if strings.Contains(err.Error(), want) {
			return
		}
		last = err
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("denial did not contain %q; last error: %v", want, last)
}

// allowedUpdate retries an allowed edit around controller status writes.
func allowedUpdate(t *testing.T, attempt func() error) {
	t.Helper()
	var last error
	for i := 0; i < 12; i++ {
		if err := attempt(); err == nil {
			return
		} else if strings.Contains(err.Error(), "the object has been modified") {
			last = err
			time.Sleep(50 * time.Millisecond)
			continue
		} else {
			t.Fatalf("allowed edit was refused: %v", err)
		}
	}
	t.Fatalf("allowed edit kept conflicting: %v", last)
}
