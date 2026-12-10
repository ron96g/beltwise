// Acceptance tests for the AgentRun lifecycle: export ingest and restart reattachment.
// Registry: acceptance/criteria.yaml (ADR-0100).
package acceptance

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/controller"
	"github.com/ron96g/beltwise/controlplane/internal/ingest"
	runtimepkg "github.com/ron96g/beltwise/controlplane/internal/runtime"
)

func testScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := factoryv1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	return scheme
}

func agentRun(name string) *factoryv1.AgentRun {
	return &factoryv1.AgentRun{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"},
		Spec: factoryv1.AgentRunSpec{
			WorkItemRef: factoryv1.LocalRef{Name: "item-1"},
			AgentRef:    factoryv1.LocalRef{Name: "developer"},
			Stage:       "implement",
			Step:        "edit",
			MaxSteps:    40,
			TTLSeconds:  900,
		},
	}
}

func testClient(t *testing.T, scheme *runtime.Scheme, objs ...client.Object) client.Client {
	t.Helper()
	return fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(objs...).
		WithStatusSubresource(&factoryv1.WorkItem{}, &factoryv1.AgentRun{}, &factoryv1.Approval{}, &factoryv1.Clarification{}, &factoryv1.Workspace{}, &factoryv1.CheckRun{}, &factoryv1.OutboxMessage{}, &factoryv1.Explanation{}, &factoryv1.Discussion{}).
		WithInterceptorFuncs(apiServerValidation()).
		Build()
}

// apiServerValidation makes the fake client reject what the API server rejects for every kind: an object name that is
// not a DNS subdomain, and a label key or value that is not valid (a value is at most 63 bytes). The fake client checks
// neither, which let labels holding long resource names reach the live cluster.
func apiServerValidation() interceptor.Funcs {
	check := func(obj client.Object) error {
		var errs []string
		if obj.GetName() != "" {
			errs = append(errs, validation.IsDNS1123Subdomain(obj.GetName())...)
		}
		for k, v := range obj.GetLabels() {
			errs = append(errs, validation.IsQualifiedName(k)...)
			for _, e := range validation.IsValidLabelValue(v) {
				errs = append(errs, fmt.Sprintf("label %s=%q: %s", k, v, e))
			}
		}
		if len(errs) > 0 {
			return fmt.Errorf("%T %q is invalid: %s", obj, obj.GetName(), strings.Join(errs, "; "))
		}
		return nil
	}
	return interceptor.Funcs{
		Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
			if err := check(obj); err != nil {
				return err
			}
			return c.Create(ctx, obj, opts...)
		},
		Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
			if err := check(obj); err != nil {
				return err
			}
			return c.Update(ctx, obj, opts...)
		},
		Patch: func(ctx context.Context, c client.WithWatch, obj client.Object, patch client.Patch, opts ...client.PatchOption) error {
			if err := c.Patch(ctx, obj, patch, opts...); err != nil {
				return err
			}
			return check(obj)
		},
	}
}

func reconcile(t *testing.T, r *controller.AgentRunReconciler, name string) {
	t.Helper()
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: name, Namespace: "default"}}); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
}

func getRun(t *testing.T, c client.Client, name string) *factoryv1.AgentRun {
	t.Helper()
	var got factoryv1.AgentRun
	if err := c.Get(context.Background(), types.NamespacedName{Name: name, Namespace: "default"}, &got); err != nil {
		t.Fatal(err)
	}
	return &got
}

// gitRun runs git in dir, failing the test on error.
func gitRun(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	// Hermetic: the host's global config (e.g. a trace2 hook writing into .git) must not race the test.
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_TERMINAL_PROMPT=0",
		"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com", "GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.com")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

// sourceRepo creates a git repository with one commit and returns its HEAD commit.
func sourceRepo(t *testing.T) (dir, head string) {
	t.Helper()
	dir = t.TempDir()
	gitRun(t, dir, "init", "-q", "-b", "main", ".")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, dir, "add", "-A")
	gitRun(t, dir, "-c", "user.email=t@example.com", "-c", "user.name=test", "commit", "-q", "-m", "init")
	head = gitRun(t, dir, "rev-parse", "HEAD")
	return dir, trim(head)
}

func trim(s string) string {
	for len(s) > 0 && (s[len(s)-1] == '\n' || s[len(s)-1] == '\r' || s[len(s)-1] == ' ') {
		s = s[:len(s)-1]
	}
	return s
}

// AC-M1-2: a run that reports a candidate commit has its export ingested into a factory-owned bare mirror, and the
// AgentRun becomes Succeeded with an exportRef.
func TestAC_M1_2_ExportIsIngestedIntoAMirror(t *testing.T) {
	src, head := sourceRepo(t)
	bundle := filepath.Join(t.TempDir(), "export.bundle")
	gitRun(t, src, "bundle", "create", "-q", bundle, "refs/heads/main")

	mirror := t.TempDir()
	run := agentRun("run-1")
	scheme := testScheme(t)
	c := testClient(t, scheme, run)

	dataPlane := runtimepkg.NewFake()
	dataPlane.Done = true
	dataPlane.Result = runtimepkg.RunResult{Status: runtimepkg.RunSucceeded}
	dataPlane.Export = runtimepkg.Export{Path: bundle, Ref: "refs/heads/main"}

	r := &controller.AgentRunReconciler{
		Client: c, Scheme: scheme, Provider: dataPlane,
		Ingestor: &ingest.GitBundleIngest{Root: mirror},
	}

	reconcile(t, r, "run-1") // start
	reconcile(t, r, "run-1") // poll -> succeed -> ingest

	got := getRun(t, c, "run-1")
	if got.Status.Phase != factoryv1.RunSucceeded {
		t.Fatalf("phase = %q, want %q", got.Status.Phase, factoryv1.RunSucceeded)
	}
	if got.Status.ExportRef != head {
		t.Fatalf("exportRef = %q, want %q", got.Status.ExportRef, head)
	}
	// The commit is present in the factory-owned bare mirror.
	have := trim(gitRun(t, filepath.Join(mirror, "run-1"), "rev-parse", "FETCH_HEAD"))
	if have != head {
		t.Fatalf("mirror FETCH_HEAD = %q, want %q", have, head)
	}
}

// AC-M1-5: a control-plane restart while a run is in progress reattaches to the run and it completes without
// duplication (the run is started once).
func TestAC_M1_5_RestartReattachesWithoutDuplication(t *testing.T) {
	run := agentRun("run-1")
	scheme := testScheme(t)
	c := testClient(t, scheme, run)

	dataPlane := runtimepkg.NewFake() // Done = false: the run is in progress

	first := &controller.AgentRunReconciler{Client: c, Scheme: scheme, Provider: dataPlane}
	reconcile(t, first, "run-1")
	if got := getRun(t, c, "run-1"); got.Status.Phase != factoryv1.RunRunning {
		t.Fatalf("phase = %q, want %q", got.Status.Phase, factoryv1.RunRunning)
	}

	// A restart: a new reconciler, same data plane. It re-derives the same run and does not start a second one.
	second := &controller.AgentRunReconciler{Client: c, Scheme: scheme, Provider: dataPlane}
	reconcile(t, second, "run-1")
	if runs := dataPlane.StartedRuns("default", "item-1"); len(runs) != 1 {
		t.Fatalf("started runs = %v, want exactly one", runs)
	}

	// The run finishes; the restarted reconciler completes it.
	dataPlane.Done = true
	dataPlane.Result = runtimepkg.RunResult{Status: runtimepkg.RunSucceeded}
	reconcile(t, second, "run-1")

	if got := getRun(t, c, "run-1"); got.Status.Phase != factoryv1.RunSucceeded {
		t.Fatalf("phase = %q, want %q", got.Status.Phase, factoryv1.RunSucceeded)
	}
	if runs := dataPlane.StartedRuns("default", "item-1"); len(runs) != 1 {
		t.Fatalf("started runs = %v, want exactly one after restart", runs)
	}
}
