// Acceptance tests for git argument hardening (M24 review, AGENTS.md rule 18): an untrusted ref or URL can never be
// read by git as an option or a remote helper, so it can never execute a command on the host.
// Registry: acceptance/criteria.yaml (ADR-0100).
package acceptance

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/gitx"
	"github.com/ron96g/beltwise/controlplane/internal/repository"
	"github.com/ron96g/beltwise/controlplane/internal/workspace"
)

func gitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	// gitx.Run, not a bare exec: the developer's global git config (e.g. a trace2 event target whose daemon writes
	// into .git after the command returned, or commit signing) must not reach the test repo, or t.TempDir's cleanup
	// races that writer ("unlinkat .git: directory not empty").
	for _, args := range [][]string{
		{"init", "-q", "-b", "main"},
		{"-c", "user.email=t@t", "-c", "user.name=t", "-c", "commit.gpgsign=false", "commit", "-q", "--allow-empty", "-m", "init"},
	} {
		if _, err := gitx.Run(context.Background(), dir, args...); err != nil {
			t.Fatalf("%v", err)
		}
	}
	return dir
}

// AC-M24-15: a ref that starts with `-` (e.g. `--upload-pack=<cmd>`) is refused by the preparer and by the API server,
// and nothing executes.
func TestAC_M24_15_RefArgumentInjectionIsRejected(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "pwned")
	src := gitRepo(t)
	remote := gitRepo(t)
	p := &workspace.GitPreparer{Root: t.TempDir()}
	for _, ref := range []string{"--upload-pack=touch " + marker, "--upload-pack=touch${IFS}" + marker, "main\n--x"} {
		// A local source whose ref is missing would be fetched from git.url: the ref must never reach `git fetch`.
		_, err := p.Prepare(context.Background(), workspace.Request{
			Namespace: "default", WorkItem: "item", BaseRef: ref,
			Repository: repository.Repository{Name: "repo", LocalPath: src, GitURL: "file://" + remote},
		})
		if err == nil || !strings.Contains(err.Error(), "git ref") {
			t.Fatalf("ref %q: err = %v, want a refusal", ref, err)
		}
		_, err = p.Prepare(context.Background(), workspace.Request{
			Namespace: "default", WorkItem: "item2", BaseRef: ref,
			Repository: repository.Repository{Name: "repo", GitURL: "file://" + remote},
		})
		if err == nil {
			t.Fatalf("remote ref %q accepted", ref)
		}
	}
	// Even past the validation, `--end-of-options` keeps git from reading the ref as an option.
	if _, err := gitx.Run(context.Background(), src, "fetch", "--quiet", "--end-of-options", "file://"+remote, "--upload-pack=touch "+marker); err == nil {
		t.Fatalf("git fetch of an option-looking ref succeeded")
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("the injected command ran: %v", err)
	}

	// The API server refuses such a revision/baseRef (CRD pattern).
	c := definitionClient(t)
	item := &factoryv1.WorkItem{
		ObjectMeta: metav1.ObjectMeta{Name: "inject", Namespace: "default"},
		Spec:       factoryv1.WorkItemSpec{Title: "x", SourceRef: factoryv1.LocalRef{Name: "manual"}, Revision: "--upload-pack=touch /tmp/x"},
	}
	if err := c.Create(context.Background(), item); err == nil {
		t.Fatalf("the API server accepted a revision starting with '-'")
	}
	ws := &factoryv1.Workspace{
		ObjectMeta: metav1.ObjectMeta{Name: "inject", Namespace: "default"},
		Spec: factoryv1.WorkspaceSpec{WorkItemRef: factoryv1.LocalRef{Name: "x"}, RepositoryRef: factoryv1.LocalRef{Name: "r"},
			BaseRef: "main extra"},
	}
	if err := c.Create(context.Background(), ws); err == nil {
		t.Fatalf("the API server accepted a baseRef with whitespace")
	}
	ok := &factoryv1.WorkItem{
		ObjectMeta: metav1.ObjectMeta{Name: "ok-rev", Namespace: "default"},
		Spec:       factoryv1.WorkItemSpec{Title: "x", SourceRef: factoryv1.LocalRef{Name: "manual"}, Revision: "origin/feature-1"},
	}
	if err := c.Create(context.Background(), ok); err != nil {
		t.Fatalf("a valid revision was refused: %v", err)
	}
	t.Cleanup(func() { _ = c.Delete(context.Background(), ok) })
}

// AC-M24-16: a remote-helper URL (`ext::<cmd>`) is refused by the preparer, and git itself refuses the protocol.
func TestAC_M24_16_RemoteHelperURLIsRejected(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "pwned")
	url := "ext::sh -c touch% " + marker
	p := &workspace.GitPreparer{Root: t.TempDir()}
	_, err := p.Prepare(context.Background(), workspace.Request{
		Namespace: "default", WorkItem: "item",
		Repository: repository.Repository{Name: "repo", GitURL: url},
	})
	if err == nil || !strings.Contains(err.Error(), "remote helper") {
		t.Fatalf("err = %v, want a remote-helper refusal", err)
	}
	// git's own allow-list (GIT_ALLOW_PROTOCOL) refuses it too.
	if _, err := gitx.Run(context.Background(), "", "clone", "--end-of-options", url, filepath.Join(t.TempDir(), "c")); err == nil {
		t.Fatalf("git cloned an ext:: url")
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("the remote helper ran: %v", err)
	}
}
