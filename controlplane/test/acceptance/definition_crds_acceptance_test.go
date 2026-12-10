// Acceptance tests for the Repository and Source definition CRDs (C1, ADR-0115).
// Registry: acceptance/criteria.yaml (ADR-0100, AGENTS.md rule 22).
package acceptance

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/checks"
	"github.com/ron96g/beltwise/controlplane/internal/controller"
	"github.com/ron96g/beltwise/controlplane/internal/repository"
	"github.com/ron96g/beltwise/controlplane/internal/source"
	"github.com/ron96g/beltwise/controlplane/internal/workspace"
)

// AC-C1-3: the composition root wires the Kubernetes-backed resolvers (and no longer reads a definition from the
// filesystem: --repositories-root / --sources-root are gone, so main.go does not compile without this wiring). A
// workspace and a check resolve a Repository CR, and the poller's listing capability lists the Source CRs.
func TestAC_C1_3_ConsumersResolveDefinitionCRs(t *testing.T) {
	scheme := testScheme(t)
	repo := &factoryv1.Repository{
		ObjectMeta: metav1.ObjectMeta{Name: "repo-a", Namespace: "default"},
		Spec: factoryv1.RepositorySpec{
			Git:       &factoryv1.RepositoryGit{DefaultBranch: "abc123"},
			Workspace: &factoryv1.RepositoryWorkspace{BaseRef: "origin/main"},
			Checks:    map[string]factoryv1.RepositoryCheck{"unit-tests": {Command: "make test"}},
		},
	}
	src := &factoryv1.Source{
		ObjectMeta: metav1.ObjectMeta{Name: "github-issues", Namespace: "default"},
		Spec:       factoryv1.SourceSpec{Type: "github"},
	}
	c := testClient(t, scheme, repo, src)
	repos := &repository.K8sResolver{Client: c, Namespace: "default"}
	sources := &source.K8sResolver{Client: c, Namespace: "default"}
	ctx := context.Background()

	// A Workspace resolves its Repository CR (not a file) and reaches Ready at the definition's pinned ref.
	ws := &factoryv1.Workspace{
		ObjectMeta: metav1.ObjectMeta{Name: "item-1-repo-a", Namespace: "default"},
		Spec: factoryv1.WorkspaceSpec{
			WorkItemRef:   factoryv1.LocalRef{Name: "item-1"},
			RepositoryRef: factoryv1.LocalRef{Name: "repo-a"},
		},
	}
	if err := c.Create(ctx, ws); err != nil {
		t.Fatal(err)
	}
	wr := &controller.WorkspaceReconciler{Client: c, Scheme: scheme, Resolver: repos, Preparer: &workspace.FakePreparer{Root: t.TempDir()}}
	if _, err := wr.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Name: ws.Name, Namespace: "default"}}); err != nil {
		t.Fatalf("workspace reconcile: %v", err)
	}
	var got factoryv1.Workspace
	if err := c.Get(ctx, types.NamespacedName{Name: ws.Name, Namespace: "default"}, &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.Phase != factoryv1.WorkspaceReady || got.Status.BaseCommit != "origin/main" {
		t.Fatalf("workspace status = %+v, want Ready at the definition's baseRef", got.Status)
	}

	// A CheckRun resolves its check's command from the Repository CR.
	cr := &factoryv1.CheckRun{
		ObjectMeta: metav1.ObjectMeta{Name: "item-1-verify-r1", Namespace: "default"},
		Spec: factoryv1.CheckRunSpec{
			WorkItemRef:   factoryv1.LocalRef{Name: "item-1"},
			RepositoryRef: factoryv1.LocalRef{Name: "repo-a"},
			Check:         "unit-tests",
			Commit:        "abc123",
		},
	}
	if err := c.Create(ctx, cr); err != nil {
		t.Fatal(err)
	}
	exec := &checks.FakeExecutor{Result: &checks.Result{Passed: true, ExitCode: 0, Log: "ok"}}
	crr := &controller.CheckRunReconciler{Client: c, Scheme: scheme, Resolver: repos, Executor: exec}
	if _, err := crr.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Name: cr.Name, Namespace: "default"}}); err != nil {
		t.Fatalf("checkrun reconcile: %v", err)
	}
	if reqs := exec.Requests(); len(reqs) != 1 || reqs[0].Command != "make test" {
		t.Fatalf("executor requests = %+v, want the command resolved from the Repository CR", reqs)
	}

	// The poller's listing capability lists the Source CRs.
	names, err := sources.Names(ctx)
	if err != nil {
		t.Fatalf("names: %v", err)
	}
	if len(names) != 1 || names[0] != "github-issues" {
		t.Fatalf("source names = %v, want [github-issues]", names)
	}
}

// definitionEnv starts a real API server (envtest) with the generated CRDs, so applying the authored definitions as CRs
// proves every declared field survives and an unknown field is rejected by the schema (ADR-0115 §3) — the fake client
// validates neither.
var (
	defEnvOnce sync.Once
	defEnv     *envtest.Environment
	defClient  client.Client
	defErr     error
)

func TestMain(m *testing.M) {
	code := m.Run()
	if defEnv != nil {
		_ = defEnv.Stop()
	}
	os.Exit(code)
}

func definitionClient(t *testing.T) client.Client {
	t.Helper()
	defEnvOnce.Do(func() {
		scheme := runtime.NewScheme()
		if err := clientgoscheme.AddToScheme(scheme); err != nil {
			defErr = err
			return
		}
		if err := factoryv1.AddToScheme(scheme); err != nil {
			defErr = err
			return
		}
		defEnv = &envtest.Environment{
			CRDDirectoryPaths:     []string{filepath.Join("..", "..", "config", "crd", "bases")},
			ErrorIfCRDPathMissing: true,
		}
		if dir := firstEnvtestBinaryDir(); dir != "" {
			defEnv.BinaryAssetsDirectory = dir
		}
		cfg, err := defEnv.Start()
		if err != nil {
			defErr = err
			return
		}
		defClient, defErr = client.New(cfg, client.Options{Scheme: scheme})
	})
	if defErr != nil {
		t.Fatalf("start envtest: %v", defErr)
	}
	return defClient
}

// firstEnvtestBinaryDir locates the envtest binaries under bin/k8s (mirrors the controller suite's helper). It returns
// an absolute path so it is independent of the process's working directory.
func firstEnvtestBinaryDir() string {
	base, err := filepath.Abs(filepath.Join("..", "..", "bin", "k8s"))
	if err != nil {
		return ""
	}
	entries, err := os.ReadDir(base)
	if err != nil {
		return ""
	}
	for _, entry := range entries {
		if entry.IsDir() {
			return filepath.Join(base, entry.Name())
		}
	}
	return ""
}

// applyDefinitionFile applies every document in a definitions file as an unstructured CR in the default namespace, so
// unmodelled fields are sent to (and stored by) the API server verbatim.
func applyDefinitionFile(t *testing.T, c client.Client, path string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	dec := utilyaml.NewYAMLOrJSONDecoder(bytes.NewReader(data), 4096)
	for {
		obj := map[string]any{}
		if err := dec.Decode(&obj); err != nil {
			if errors.Is(err, io.EOF) {
				return
			}
			t.Fatalf("decode %s: %v", path, err)
		}
		if len(obj) == 0 {
			continue
		}
		u := &unstructured.Unstructured{Object: obj}
		u.SetNamespace("default")
		if err := c.Create(context.Background(), u); err != nil {
			t.Fatalf("apply %s %s: %v", u.GetKind(), u.GetName(), err)
		}
	}
}

func getUnstructured(t *testing.T, c client.Client, kind, name string) *unstructured.Unstructured {
	t.Helper()
	u := &unstructured.Unstructured{}
	u.SetGroupVersionKind(factoryv1.GroupVersion.WithKind(kind))
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: "default", Name: name}, u); err != nil {
		t.Fatalf("get %s/%s: %v", kind, name, err)
	}
	return u
}

// AC-C1-4: the definition specs are fully typed (ADR-0115 §3): the authored definitions (repositories/*.yaml,
// sources/*.yaml) apply as CRs with every declared field preserved, and an unknown spec field is rejected by the API
// server — the schema is the contract, not a preserve-everything bucket. Only the genuinely per-vendor sub-objects
// stay open (Repository.observability, Source.connection, Source.sync.filter, Source.writeBack.issues.fields).
func TestAC_C1_4_DefinitionSpecsAreStronglyTyped(t *testing.T) {
	c := definitionClient(t)
	ctx := context.Background()

	applyDefinitionFile(t, c, filepath.Join(definitionsRoot, "repositories", "repositories.yaml"))
	applyDefinitionFile(t, c, filepath.Join(definitionsRoot, "sources", "sources.yaml"))

	// (a) Every declared Repository field round-trips: a typed field is never pruned.
	sf := getUnstructured(t, c, "Repository", "software-factory")
	if enabled, found, _ := unstructured.NestedBool(sf.Object, "spec", "index", "enabled"); !found || !enabled {
		t.Fatalf("spec.index.enabled pruned: %v", sf.Object["spec"])
	}
	if typ, found, _ := unstructured.NestedString(sf.Object, "spec", "index", "type"); !found || typ != "ripgrep" {
		t.Fatalf("spec.index.type pruned: %v", sf.Object["spec"])
	}
	if inc, found, _ := unstructured.NestedStringSlice(sf.Object, "spec", "index", "include"); !found || len(inc) == 0 {
		t.Fatalf("spec.index.include pruned: %v", sf.Object["spec"])
	}
	if docs, found, _ := unstructured.NestedStringSlice(sf.Object, "spec", "context", "docs"); !found || len(docs) == 0 {
		t.Fatalf("spec.context.docs pruned: %v", sf.Object["spec"])
	}
	owners, found, _ := unstructured.NestedSlice(sf.Object, "spec", "context", "owners")
	if !found || len(owners) == 0 {
		t.Fatalf("spec.context.owners pruned: %v", sf.Object["spec"])
	}
	if role, _, _ := unstructured.NestedString(owners[0].(map[string]any), "role"); role != "tech-lead" {
		t.Fatalf("spec.context.owners[0].role pruned: %v", owners[0])
	}
	if _, found, _ := unstructured.NestedString(sf.Object, "spec", "sandboxRef", "name"); !found {
		t.Fatalf("spec.sandboxRef pruned: %v", sf.Object["spec"])
	}
	if cmd, found, _ := unstructured.NestedString(sf.Object, "spec", "checks", "build", "command"); !found || cmd == "" {
		t.Fatalf("spec.checks.build.command pruned: %v", sf.Object["spec"])
	}
	if checks, found, _ := unstructured.NestedStringSlice(sf.Object, "spec", "verification", "requiredChecks"); !found || len(checks) == 0 {
		t.Fatalf("spec.verification.requiredChecks pruned: %v", sf.Object["spec"])
	}
	if waive, found, _ := unstructured.NestedSlice(sf.Object, "spec", "verification", "autoWaive"); !found || len(waive) == 0 {
		t.Fatalf("spec.verification.autoWaive pruned: %v", sf.Object["spec"])
	}
	if ref, found, _ := unstructured.NestedString(sf.Object, "spec", "workspace", "baseRef"); !found || ref == "" {
		t.Fatalf("spec.workspace.baseRef pruned: %v", sf.Object["spec"])
	}
	if setup, found, _ := unstructured.NestedStringSlice(sf.Object, "spec", "workspace", "setup"); !found || len(setup) == 0 {
		t.Fatalf("spec.workspace.setup pruned: %v", sf.Object["spec"])
	}

	// A Repository's git.commit, moduleScope and review policy round-trip.
	cp := getUnstructured(t, c, "Repository", "controlplane")
	if hooks, found, _ := unstructured.NestedString(cp.Object, "spec", "git", "commit", "hooks"); !found || hooks != "pre-commit" {
		t.Fatalf("spec.git.commit.hooks pruned: %v", cp.Object["spec"])
	}
	if convention, found, _ := unstructured.NestedString(cp.Object, "spec", "git", "commit", "convention"); !found || convention != "conventional" {
		t.Fatalf("spec.git.commit.convention pruned: %v", cp.Object["spec"])
	}
	// ADR-0155: the graph field is deprecated; the typed extraNonBuildPaths round-trip instead.
	if extra, found, _ := unstructured.NestedStringSlice(cp.Object, "spec", "moduleScope", "extraNonBuildPaths"); !found || len(extra) == 0 {
		t.Fatalf("spec.moduleScope.extraNonBuildPaths pruned: %v", cp.Object["spec"])
	}
	if shared, found, _ := unstructured.NestedStringSlice(cp.Object, "spec", "moduleScope", "sharedPaths"); !found || len(shared) == 0 {
		t.Fatalf("spec.moduleScope.sharedPaths pruned: %v", cp.Object["spec"])
	}
	if paths, found, _ := unstructured.NestedStringSlice(cp.Object, "spec", "review", "generatedPaths"); !found || len(paths) == 0 {
		t.Fatalf("spec.review.generatedPaths pruned: %v", cp.Object["spec"])
	}

	// The per-vendor observability sub-object stays open: an unknown backend field survives (ADR-0115 §3).
	obs := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "factory.ai-dlc.io/v1alpha1",
		"kind":       "Repository",
		"metadata":   map[string]any{"name": "obs-open", "namespace": "default"},
		"spec": map[string]any{
			"git":           map[string]any{"url": "https://example.com/obs.git"},
			"observability": map[string]any{"service": "obs", "backendSpecific": "kept"},
		},
	}}
	if err := c.Create(ctx, obs); err != nil {
		t.Fatalf("create obs repository: %v", err)
	}
	if v, found, _ := unstructured.NestedString(getUnstructured(t, c, "Repository", "obs-open").Object, "spec", "observability", "backendSpecific"); !found || v != "kept" {
		t.Fatalf("spec.observability did not preserve the backend-specific field: %v", obs.Object["spec"])
	}

	// (b) An unknown spec field is rejected: the schema is the contract (strong typing, no spec-level escape hatch).
	bogusRepo := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "factory.ai-dlc.io/v1alpha1",
		"kind":       "Repository",
		"metadata":   map[string]any{"name": "bogus-repo", "namespace": "default"},
		"spec": map[string]any{
			"git":   map[string]any{"url": "https://example.com/bogus.git"},
			"bogus": true,
		},
	}}
	if err := c.Create(ctx, bogusRepo, client.FieldValidation(metav1.FieldValidationStrict)); err == nil {
		t.Fatal("a Repository with an unknown spec field should be rejected (strong typing)")
	}

	// (a) Every declared Source field round-trips.
	issues := getUnstructured(t, c, "Source", "github-issues")
	if title, found, _ := unstructured.NestedString(issues.Object, "spec", "mapping", "title"); !found || title != "title" {
		t.Fatalf("spec.mapping pruned: %v", issues.Object["spec"])
	}
	if repo, found, _ := unstructured.NestedString(issues.Object, "spec", "connection", "repo"); !found || repo == "" {
		t.Fatalf("spec.connection.repo pruned: %v", issues.Object["spec"])
	}
	if mode, found, _ := unstructured.NestedString(issues.Object, "spec", "sync", "mode"); !found || mode != "webhook" {
		t.Fatalf("spec.sync.mode pruned: %v", issues.Object["spec"])
	}
	if bi, found, _ := unstructured.NestedBool(issues.Object, "spec", "sync", "bidirectional"); !found || !bi {
		t.Fatalf("spec.sync.bidirectional pruned: %v", issues.Object["spec"])
	}
	if wf, found, _ := unstructured.NestedString(issues.Object, "spec", "defaults", "workflowRef", "name"); !found || wf == "" {
		t.Fatalf("spec.defaults.workflowRef pruned: %v", issues.Object["spec"])
	}
	if refs, found, _ := unstructured.NestedSlice(issues.Object, "spec", "defaults", "repositoryRefs"); !found || len(refs) == 0 {
		t.Fatalf("spec.defaults.repositoryRefs pruned: %v", issues.Object["spec"])
	}

	jira := getUnstructured(t, c, "Source", "jira-main")
	if project, found, _ := unstructured.NestedString(jira.Object, "spec", "writeBack", "issues", "project"); !found || project != "DHEI" {
		t.Fatalf("spec.writeBack.issues.project pruned: %v", jira.Object["spec"])
	}
	if jql, found, _ := unstructured.NestedString(jira.Object, "spec", "sync", "filter", "jql"); !found || jql == "" {
		t.Fatalf("spec.sync.filter.jql pruned: %v", jira.Object["spec"])
	}
	if deployment, found, _ := unstructured.NestedString(jira.Object, "spec", "connection", "deployment"); !found || deployment != "datacenter" {
		t.Fatalf("spec.connection.deployment pruned: %v", jira.Object["spec"])
	}
	// The per-vendor writeBack.issues.fields value stays open (an arbitrary JSON object).
	if v, found, _ := unstructured.NestedString(jira.Object, "spec", "writeBack", "issues", "fields", "customfield_18514"); !found || v == "" {
		t.Fatalf("spec.writeBack.issues.fields pruned: %v", jira.Object["spec"])
	}

	servicedesk := getUnstructured(t, c, "Source", "jira-servicedesk")
	if vis, found, _ := unstructured.NestedStringSlice(servicedesk.Object, "spec", "writeBack", "replyVisibilities"); !found || len(vis) == 0 {
		t.Fatalf("spec.writeBack.replyVisibilities pruned: %v", servicedesk.Object["spec"])
	}
	if transitions, found, _ := unstructured.NestedBool(servicedesk.Object, "spec", "writeBack", "transitions"); !found || !transitions {
		t.Fatalf("spec.writeBack.transitions pruned: %v", servicedesk.Object["spec"])
	}
	prs := getUnstructured(t, c, "Source", "github-pull-requests")
	if reviews, found, _ := unstructured.NestedStringSlice(prs.Object, "spec", "writeBack", "pullRequestReviews"); !found || len(reviews) == 0 {
		t.Fatalf("spec.writeBack.pullRequestReviews pruned: %v", prs.Object["spec"])
	}

	// An unknown Source spec field is rejected too.
	bogusSource := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "factory.ai-dlc.io/v1alpha1",
		"kind":       "Source",
		"metadata":   map[string]any{"name": "bogus-source", "namespace": "default"},
		"spec":       map[string]any{"type": "github", "bogus": true},
	}}
	if err := c.Create(ctx, bogusSource, client.FieldValidation(metav1.FieldValidationStrict)); err == nil {
		t.Fatal("a Source with an unknown spec field should be rejected (strong typing)")
	}

	// A named Repository and Source still resolve from the applied CRs through the Kubernetes-backed resolvers.
	repo, err := (&repository.K8sResolver{Client: c, Namespace: "default"}).Resolve(ctx, "software-factory")
	if err != nil {
		t.Fatalf("resolve repository: %v", err)
	}
	if repo.BaseRef != "origin/main" || repo.Checks["build"].Command == "" {
		t.Fatalf("resolved repository = %+v", repo)
	}
	src, err := (&source.K8sResolver{Client: c, Namespace: "default"}).Resolve(ctx, "github-issues")
	if err != nil {
		t.Fatalf("resolve source: %v", err)
	}
	if src.Type != "github" || src.Connection.Repo != "ron96g/software-factory" || !src.Sync.Bidirectional {
		t.Fatalf("resolved source = %+v", src)
	}
}
