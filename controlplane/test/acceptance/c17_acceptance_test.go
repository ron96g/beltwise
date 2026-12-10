// Acceptance tests for C17 — readiness checks run only on the modules a change affects (ADR-0155), with real git
// mirrors and a real bwrap sandbox. Registry: acceptance/criteria.yaml.
package acceptance

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/checks"
	"github.com/ron96g/beltwise/controlplane/internal/controller"
	"github.com/ron96g/beltwise/controlplane/internal/ingest"
	"github.com/ron96g/beltwise/controlplane/internal/repository"
	"github.com/ron96g/beltwise/controlplane/internal/scope"
)

// monorepo builds a fixture monorepo — admin (+ admin/api, no Makefile → folds into admin), common, spectre (replace
// → admin), docs — commits the base, applies the change files on top, and ingests the result into a factory mirror.
// It returns the mirror root, the base and the candidate commit.
func monorepo(t *testing.T, single bool, change map[string]string) (root, base, head string) {
	t.Helper()
	src := t.TempDir()
	gitRun(t, src, "init", "-q", "-b", "main", ".")
	files := map[string]string{
		"README.md":        "# fixture\n",
		"docs/guide.md":    "guide\n",
		"admin/go.mod":     "module x/admin\n\ngo 1.21\n\nreplace x/common => ../common\n",
		"admin/Makefile":   "build:\n",
		"admin/a.go":       "package admin\n",
		"admin/api/go.mod": "module x/admin/api\n\ngo 1.21\n",
		"admin/api/t.go":   "package api\n",
		"common/go.mod":    "module x/common\n\ngo 1.21\n",
		"common/Makefile":  "build:\n",
		"common/c.go":      "package common\n",
		"spectre/go.mod":   "module x/spectre\n\ngo 1.21\n\nreplace x/admin => ../admin\n",
		"spectre/Makefile": "build:\n",
		"spectre/s.go":     "package spectre\n",
	}
	if single {
		files = map[string]string{"go.mod": "module x\n\ngo 1.21\n", "main.go": "package main\n", "docs/guide.md": "guide\n"}
	}
	write := func(fs map[string]string) {
		for name, body := range fs {
			p := filepath.Join(src, name)
			_ = os.MkdirAll(filepath.Dir(p), 0o755)
			if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		gitRun(t, src, "add", "-A")
		gitRun(t, src, "commit", "-q", "--allow-empty", "-m", "c")
	}
	write(files)
	base = strings.TrimSpace(gitRun(t, src, "rev-parse", "HEAD"))
	write(change)
	head = strings.TrimSpace(gitRun(t, src, "rev-parse", "HEAD"))
	root = t.TempDir()
	mirror := filepath.Join(root, "run-1")
	gitRun(t, "", "init", "--bare", "-q", mirror)
	gitRun(t, mirror, "fetch", "-q", src, "main:refs/heads/main")
	return root, base, head
}

// scopedCheck reconciles one scoped CheckRun of tier (and an optional verification minScope) against the mirror, in the real bwrap sandbox.
func scopedCheck(t *testing.T, root, base, head, tier string, minScope ...string) factoryv1.CheckRun {
	t.Helper()
	if _, err := exec.LookPath("bwrap"); err != nil {
		t.Skip("bwrap is not available")
	}
	scheme := testScheme(t)
	cr := &factoryv1.CheckRun{ObjectMeta: metav1.ObjectMeta{Name: "c1", Namespace: "default"},
		Spec: factoryv1.CheckRunSpec{WorkItemRef: factoryv1.LocalRef{Name: "item-1"}, RepositoryRef: factoryv1.LocalRef{Name: "mono"}, Check: "build", Commit: head, ScopeTier: tier}}
	ws := &factoryv1.Workspace{ObjectMeta: metav1.ObjectMeta{Name: "item-1-mono", Namespace: "default"},
		Spec: factoryv1.WorkspaceSpec{WorkItemRef: factoryv1.LocalRef{Name: "item-1"}, RepositoryRef: factoryv1.LocalRef{Name: "mono"}}}
	ws.Status.BaseCommit = base
	c := testClient(t, scheme, cr, ws)
	repos := &repository.MemoryResolver{Repos: map[string]repository.Repository{"mono": {Name: "mono", Checks: map[string]repository.Check{"build": {
		Command:       `echo "full run scope=$FACTORY_SCOPE"`,
		ScopedCommand: `echo "scoped run scope=$FACTORY_SCOPE modules=$FACTORY_MODULES paths=$FACTORY_MODULE_PATHS"`,
		Scoped:        true}}}}}
	if len(minScope) > 0 {
		m := repos.Repos["mono"]
		m.MinScope = minScope[0]
		repos.Repos["mono"] = m
	}
	r := &controller.CheckRunReconciler{Client: c, Scheme: scheme, Resolver: repos, Executor: &checks.BwrapExecutor{Root: root},
		Scope: scope.MirrorResolver{Locate: func(ctx context.Context, commit string) (string, error) { return ingest.Locate(ctx, root, commit) }}}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: "c1"}}); err != nil {
		t.Fatal(err)
	}
	var got factoryv1.CheckRun
	_ = c.Get(context.Background(), types.NamespacedName{Namespace: "default", Name: "c1"}, &got)
	return got
}

// AC-C17-3: a change to admin/api (folded into admin) and docs runs a readiness check (tier changed) only on admin —
// the scoped command gets FACTORY_SCOPE,
// FACTORY_MODULES and FACTORY_MODULE_PATHS in the bwrap sandbox, the evidence header names the scope and the CheckRun
// records it.
func TestAC_C17_3_ScopedChecksRunOnTheChangedModules(t *testing.T) {
	root, base, head := monorepo(t, false, map[string]string{"admin/api/t.go": "package api // changed\n", "docs/guide.md": "new\n"})
	got := scopedCheck(t, root, base, head, "changed")
	log := got.Status.Evidence.Log
	if got.Status.Result != factoryv1.CheckPass || !strings.Contains(log, "scoped run scope=changed modules=admin paths=admin") ||
		!strings.Contains(log, "=== scope: changed [admin] —") || got.Status.Scope == nil || got.Status.Scope.Mode != "changed" ||
		strings.Join(got.Status.Scope.Modules, ",") != "admin" {
		t.Fatalf("changed tier = %+v %q", got.Status.Scope, log)
	}
}

// AC-C17-4: a repository with a single module always runs the plain command in full; a change touching only non-build
// paths makes a scoped check not applicable — recorded as passed, not run, with the reason; a change to a path no
// module owns runs in full.
func TestAC_C17_4_FullAndNotApplicable(t *testing.T) {
	root, base, head := monorepo(t, true, map[string]string{"main.go": "package main // changed\n"})
	got := scopedCheck(t, root, base, head, "changed")
	if !strings.Contains(got.Status.Evidence.Log, "full run scope=full") || got.Status.Scope.Mode != "full" {
		t.Fatalf("single module = %q", got.Status.Evidence.Log)
	}
	root, base, head = monorepo(t, false, map[string]string{"docs/guide.md": "only docs\n", "README.md": "# readme\n"})
	got = scopedCheck(t, root, base, head, "changed")
	if got.Status.Result != factoryv1.CheckPass || !strings.HasPrefix(got.Status.Message, "not applicable: only non-build paths changed") ||
		strings.Contains(got.Status.Evidence.Log, "full run") || strings.Contains(got.Status.Evidence.Log, "scoped run") {
		t.Fatalf("non-build = %q %q", got.Status.Message, got.Status.Evidence.Log)
	}
	root, base, head = monorepo(t, false, map[string]string{"scripts/x.sh": "echo\n"})
	got = scopedCheck(t, root, base, head, "changed")
	if !strings.Contains(got.Status.Evidence.Log, "full run scope=full") || !strings.Contains(got.Status.Scope.Reason, "belongs to no module") {
		t.Fatalf("unowned = %+v", got.Status.Scope)
	}
}
