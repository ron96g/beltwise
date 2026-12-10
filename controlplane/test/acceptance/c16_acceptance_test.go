// Acceptance tests for C16 — sandbox profiles provide their declared tools (ADR-0154), in a real bwrap sandbox.
// Registry: acceptance/criteria.yaml.
package acceptance

import (
	"archive/zip"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/backend"
	"github.com/ron96g/beltwise/controlplane/internal/checks"
	"github.com/ron96g/beltwise/controlplane/internal/controller"
	"github.com/ron96g/beltwise/controlplane/internal/repository"
)

// localGoProxy writes a file-based Go module proxy serving example.com/hello@v1.0.0 (a tiny command), so `go install`
// runs hermetically (GOPROXY=file://…, no network).
func localGoProxy(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	v := filepath.Join(dir, "example.com", "hello", "@v")
	if err := os.MkdirAll(v, 0o755); err != nil {
		t.Fatal(err)
	}
	mod := "module example.com/hello\n\ngo 1.21\n"
	files := map[string]string{
		"list":        "v1.0.0\n",
		"v1.0.0.info": `{"Version":"v1.0.0","Time":"2026-01-01T00:00:00Z"}`,
		"v1.0.0.mod":  mod,
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(v, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	f, err := os.Create(filepath.Join(v, "v1.0.0.zip"))
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(f)
	for name, body := range map[string]string{"go.mod": mod, "main.go": "package main\n\nimport \"fmt\"\n\nfunc main() { fmt.Println(\"hello from the toolchain\") }\n"} {
		w, _ := z.Create("example.com/hello@v1.0.0/" + name)
		_, _ = w.Write([]byte(body))
	}
	_ = z.Close()
	_ = f.Close()
	return dir
}

func toolProfile(proxy string, tools ...backend.Tool) backend.Profile {
	return backend.Profile{Name: "go-tools", NetworkMode: "none",
		Env:    map[string]string{"GOTOOLCHAIN": "local", "GOPROXY": "file://" + proxy, "GOSUMDB": "off", "GOFLAGS": "-mod=mod -modcacherw"},
		Caches: []backend.Cache{{Name: "gomod", Env: "GOMODCACHE"}, {Name: "gobuild", Env: "GOCACHE"}},
		Tools:  tools}
}

var helloTool = backend.Tool{Name: "hello", Provides: "bin/hello", Type: "goInstall", With: json.RawMessage(`{"module":"example.com/hello@v1.0.0"}`)}

// AC-C16-2: a goInstall tool is provisioned once — inside a sandbox of the profile, from a local module proxy — into the
// profile's toolchain cache, and a check runs it from PATH; a second check reuses it (no reinstall); the evidence
// header lists the provided tools.
func TestAC_C16_2_AGoInstallToolIsProvisionedOnceAndOnPath(t *testing.T) {
	root, commit := goModuleMirror(t)
	cacheRoot := t.TempDir()
	proxy := localGoProxy(t)
	exec := goExecutor(t, root, cacheRoot)
	exec.Binds = append(exec.Binds, proxy)
	ctx := context.Background()
	res, err := exec.Execute(ctx, checks.Request{Commit: commit, Profile: toolProfile(proxy, helloTool), Command: `hello && test "$(command -v hello)" = /factory-tools/bin/hello`})
	if err != nil || !res.Passed || !strings.Contains(res.Log, "hello from the toolchain") || !strings.Contains(res.Log, "=== toolchain: tools=hello ===") {
		t.Fatalf("first check = %+v %v", res, err)
	}
	logFile := filepath.Join(backend.ToolsDir(cacheRoot, "go-tools"), ".logs", "hello.log")
	before, err := os.Stat(logFile)
	if err != nil {
		t.Fatalf("no provisioning log: %v", err)
	}
	res, _ = exec.Execute(ctx, checks.Request{Commit: commit, Profile: toolProfile(proxy, helloTool), Command: `hello && ! touch /factory-tools/bin/x`})
	after, _ := os.Stat(logFile)
	if !res.Passed || !after.ModTime().Equal(before.ModTime()) {
		t.Fatalf("second check = %+v (reinstalled: %v)", res, !after.ModTime().Equal(before.ModTime()))
	}
}

// AC-C16-3: a tool whose installer fails (e.g. a command needing a binary the sandbox lacks) is reported, never faked:
// the evidence header says FAILED with the reason, and a failing check's CheckRun message names the tool.
func TestAC_C16_3_AFailingInstallerIsSurfacedOnTheCheckRun(t *testing.T) {
	root, commit := goModuleMirror(t)
	exec := goExecutor(t, root, t.TempDir())
	broken := backend.Tool{Name: "codespell", Provides: "bin/codespell", Type: "command", With: json.RawMessage(`{"command":"no-such-uv tool install codespell"}`)}
	res, err := exec.Execute(context.Background(), checks.Request{Commit: commit, Profile: toolProfile(t.TempDir(), broken), Command: "codespell"})
	if err != nil || res.Passed || !strings.Contains(res.Log, "FAILED codespell") || !strings.Contains(res.ToolFailure, "tool codespell could not be provisioned") {
		t.Fatalf("result = %+v %v", res, err)
	}

	// The CheckRun controller puts it in the CheckRun's message.
	scheme := testScheme(t)
	cr := &factoryv1.CheckRun{ObjectMeta: metav1.ObjectMeta{Name: "c1", Namespace: "default"},
		Spec: factoryv1.CheckRunSpec{WorkItemRef: factoryv1.LocalRef{Name: "item-1"}, RepositoryRef: factoryv1.LocalRef{Name: "repo-a"}, Check: "lint", Commit: commit}}
	c := testClient(t, scheme, cr)
	r := &controller.CheckRunReconciler{Client: c, Scheme: scheme,
		Executor: &checks.FakeExecutor{Result: &checks.Result{ExitCode: 127, Log: "codespell: not found", ToolFailure: res.ToolFailure}},
		Resolver: &repository.MemoryResolver{Repos: map[string]repository.Repository{"repo-a": {Name: "repo-a", Checks: map[string]repository.Check{"lint": {Command: "codespell"}}}}}}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: "c1"}}); err != nil {
		t.Fatal(err)
	}
	var got factoryv1.CheckRun
	_ = c.Get(context.Background(), types.NamespacedName{Namespace: "default", Name: "c1"}, &got)
	if !strings.Contains(got.Status.Message, "tool codespell could not be provisioned") {
		t.Fatalf("message = %q", got.Status.Message)
	}
}
