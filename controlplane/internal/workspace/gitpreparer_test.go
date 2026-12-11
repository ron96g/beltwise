package workspace

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ron96g/beltwise/controlplane/internal/credential"
	"github.com/ron96g/beltwise/controlplane/internal/secret"

	"github.com/ron96g/beltwise/controlplane/internal/repository"
)

func testGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	// Hermetic: no host git config (a trace2 hook there can write into .git asynchronously and race the cleanup).
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_TERMINAL_PROMPT=0",
		"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com", "GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.com")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

func trim(s string) string {
	for len(s) > 0 && (s[len(s)-1] == '\n' || s[len(s)-1] == '\r' || s[len(s)-1] == ' ') {
		s = s[:len(s)-1]
	}
	return s
}

// sourceWorkTree creates a git work tree with one commit and returns its path and HEAD commit.
func sourceWorkTree(t *testing.T) (dir, commit string) {
	t.Helper()
	dir = t.TempDir()
	testGit(t, dir, "init", "-q", "-b", "main", ".")
	if err := os.WriteFile(filepath.Join(dir, "hello.txt"), []byte("pinned content\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	testGit(t, dir, "add", "-A")
	testGit(t, dir, "-c", "user.email=t@example.com", "-c", "user.name=t", "commit", "-q", "-m", "init")
	return dir, trim(testGit(t, dir, "rev-parse", "HEAD"))
}

func TestGitPreparerMaterializesPinnedCommit(t *testing.T) {
	src, commit := sourceWorkTree(t)
	root := t.TempDir()
	p := &GitPreparer{Root: root}

	req := Request{
		Namespace:  "default",
		WorkItem:   "item-1",
		Repository: repository.Repository{Name: "repo", LocalPath: src},
	}
	prepared, err := p.Prepare(context.Background(), req)
	if err != nil {
		t.Fatalf("prepare: %v", err)
	}
	if prepared.BaseCommit != commit {
		t.Fatalf("baseCommit = %q, want %q", prepared.BaseCommit, commit)
	}
	if prepared.HeadCommit != commit {
		t.Fatalf("headCommit = %q, want %q", prepared.HeadCommit, commit)
	}
	data, err := os.ReadFile(filepath.Join(prepared.Path, "hello.txt"))
	if err != nil {
		t.Fatalf("read pinned file: %v", err)
	}
	if string(data) != "pinned content\n" {
		t.Fatalf("pinned content = %q", data)
	}

	// Idempotent: re-preparing returns the same materialized workspace.
	again, err := p.Prepare(context.Background(), req)
	if err != nil {
		t.Fatalf("prepare again: %v", err)
	}
	if again.Path != prepared.Path || again.BaseCommit != commit || again.HeadCommit != commit {
		t.Fatalf("re-prepare = %+v, want %+v", again, prepared)
	}

	// The source checkout is untouched (its HEAD is unchanged and it is still a work tree).
	if head := trim(testGit(t, src, "rev-parse", "HEAD")); head != commit {
		t.Fatalf("source HEAD = %q, want %q (the source must not be mutated)", head, commit)
	}
}

func TestGitPreparerRefusesNonGitPath(t *testing.T) {
	notGit := t.TempDir()
	p := &GitPreparer{Root: t.TempDir()}

	_, err := p.Prepare(context.Background(), Request{Repository: repository.Repository{Name: "repo", LocalPath: notGit}})
	if err == nil {
		t.Fatal("expected an error for a non-git path")
	}
	if _, statErr := os.Stat(notGit); statErr != nil {
		t.Fatalf("the source path was removed: %v", statErr)
	}
}

func TestGitPreparerRemoveRefusesOutsideRoot(t *testing.T) {
	root := t.TempDir()
	p := &GitPreparer{Root: root}

	outside := t.TempDir()
	if err := p.Remove(context.Background(), outside); err == nil {
		t.Fatal("expected Remove to refuse a path outside the root")
	}
	if _, err := os.Stat(outside); err != nil {
		t.Fatalf("the outside path was removed: %v", err)
	}

	inside := filepath.Join(root, "a", "b")
	if err := os.MkdirAll(inside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := p.Remove(context.Background(), inside); err != nil {
		t.Fatalf("remove inside: %v", err)
	}
	if _, err := os.Stat(inside); err == nil {
		t.Fatal("inside path still exists after Remove")
	}
}

// recordingSecrets is a SecretResolver that records the names it was asked for (a test seam).
type recordingSecrets struct {
	values map[string]string
	calls  []string
}

func (r *recordingSecrets) Secret(_ context.Context, ref secret.Ref) (string, error) {
	name := ref.Name + "/" + ref.Key
	r.calls = append(r.calls, name)
	v, ok := r.values[name]
	if !ok {
		return "", fmt.Errorf("unknown secret %q", name)
	}
	return v, nil
}

// bareRemote stands in for a remote: it is a bare clone of a source work tree with one commit.
func bareRemote(t *testing.T) (url, commit string) {
	t.Helper()
	src, commit := sourceWorkTree(t)
	bare := t.TempDir()
	remote := filepath.Join(bare, "remote.git")
	testGit(t, bare, "clone", "--bare", "-q", src, remote)
	return "file://" + remote, commit
}

// AC-C5-2: a Workspace can be materialized from a remote repository: when the Repository names git.url and no local
// path, the preparer clones it and pins workspace.baseRef as baseCommit (ADR-0102 §6, ADR-0120).
func TestAC_C5_2_GitPreparerClonesRemoteAndPinsBaseRef(t *testing.T) {
	url, commit := bareRemote(t)
	root := t.TempDir()
	p := &GitPreparer{Root: root}
	req := Request{
		Namespace: "default",
		WorkItem:  "item-1",
		Repository: repository.Repository{
			Name:          "shop-backend",
			GitURL:        url,
			DefaultBranch: "main",
			BaseRef:       "origin/main",
		},
	}

	prepared, err := p.Prepare(context.Background(), req)
	if err != nil {
		t.Fatalf("prepare remote: %v", err)
	}
	if prepared.BaseCommit != commit || prepared.HeadCommit != commit {
		t.Fatalf("prepared = %+v, want base/head %q", prepared, commit)
	}
	data, err := os.ReadFile(filepath.Join(prepared.Path, "hello.txt"))
	if err != nil {
		t.Fatalf("read pinned file: %v", err)
	}
	if string(data) != "pinned content\n" {
		t.Fatalf("pinned content = %q", data)
	}

	// Idempotent: re-preparing returns the same materialized workspace.
	again, err := p.Prepare(context.Background(), req)
	if err != nil {
		t.Fatalf("prepare again: %v", err)
	}
	if again.Path != prepared.Path || again.BaseCommit != commit || again.HeadCommit != commit {
		t.Fatalf("re-prepare = %+v, want %+v", again, prepared)
	}
}

// AC-C5-2 (continued): the base ref resolves in a fresh clone for both a bare branch name and a commit, and a ref that
// is not present fails clearly.
func TestAC_C5_2_ResolvesBranchAndCommitAndFailsOnMissingRef(t *testing.T) {
	url, commit := bareRemote(t)

	// A bare branch name resolves through `origin/<branch>`.
	branchRoot := t.TempDir()
	bp := &GitPreparer{Root: branchRoot}
	got, err := bp.Prepare(context.Background(), Request{
		Repository: repository.Repository{Name: "r", GitURL: url, BaseRef: "main"},
	})
	if err != nil {
		t.Fatalf("prepare by branch: %v", err)
	}
	if got.BaseCommit != commit {
		t.Fatalf("branch baseCommit = %q, want %q", got.BaseCommit, commit)
	}

	// A commit pins exactly that commit.
	commitRoot := t.TempDir()
	cp := &GitPreparer{Root: commitRoot}
	got, err = cp.Prepare(context.Background(), Request{
		Repository: repository.Repository{Name: "r", GitURL: url, BaseRef: commit},
	})
	if err != nil {
		t.Fatalf("prepare by commit: %v", err)
	}
	if got.BaseCommit != commit {
		t.Fatalf("commit baseCommit = %q, want %q", got.BaseCommit, commit)
	}

	// A ref that is not present fails clearly and names the ref.
	missingRoot := t.TempDir()
	mp := &GitPreparer{Root: missingRoot}
	_, err = mp.Prepare(context.Background(), Request{
		Repository: repository.Repository{Name: "r", GitURL: url, BaseRef: "does-not-exist"},
	})
	if err == nil {
		t.Fatal("expected an error for a missing base ref")
	}
	if !strings.Contains(err.Error(), "does-not-exist") {
		t.Fatalf("error does not name the missing ref: %v", err)
	}
}

// AC-C5-2 (continued): a private remote's token is resolved from git.secretRef and used for the clone without ever
// being logged or embedded in the materialized workspace (rule 16).
func TestAC_C5_2_PrivateRemoteTokenIsUsedAndNeverLeaks(t *testing.T) {
	url, commit := bareRemote(t)
	const token = "ghp_do-not-leak-this-token"
	secrets := &recordingSecrets{values: map[string]string{"github-token/token": token}}
	p := &GitPreparer{Root: t.TempDir(), Tokens: credential.NewStatic(secrets)}

	prepared, err := p.Prepare(context.Background(), Request{
		Repository: repository.Repository{Name: "private", GitURL: url, DefaultBranch: "main", GitCredential: credential.FromSecret(secret.Ref{Namespace: "default", Name: "github-token", Key: "token"})},
	})
	if err != nil {
		t.Fatalf("prepare private remote: %v", err)
	}
	if prepared.BaseCommit != commit {
		t.Fatalf("baseCommit = %q, want %q", prepared.BaseCommit, commit)
	}
	// The token path was exercised: the preparer resolved the named secret.
	if len(secrets.calls) != 1 || secrets.calls[0] != "github-token/token" {
		t.Fatalf("secret resolver calls = %v, want [github-token/token]", secrets.calls)
	}
	// The token is never embedded in the materialized workspace (e.g. its git config).
	cfg, err := os.ReadFile(filepath.Join(prepared.Path, ".git", "config"))
	if err != nil {
		t.Fatalf("read workspace git config: %v", err)
	}
	if strings.Contains(string(cfg), token) {
		t.Fatalf("the token leaked into the workspace git config: %s", cfg)
	}

	// A clone failure does not leak the token either.
	_, err = p.Prepare(context.Background(), Request{
		Repository: repository.Repository{
			Name: "private-unreachable", GitURL: "https://127.0.0.1:1/repo.git", DefaultBranch: "main", GitCredential: credential.FromSecret(secret.Ref{Namespace: "default", Name: "github-token", Key: "token"}),
		},
	})
	if err == nil {
		t.Fatal("expected an error cloning an unreachable remote")
	}
	if strings.Contains(err.Error(), token) {
		t.Fatalf("the token leaked into the clone error: %v", err)
	}
}

// A repository with neither a local path nor a git url is a clear error.
func TestGitPreparerRefusesNoSource(t *testing.T) {
	p := &GitPreparer{Root: t.TempDir()}
	_, err := p.Prepare(context.Background(), Request{Repository: repository.Repository{Name: "r"}})
	if err == nil {
		t.Fatal("expected an error for a repository with no local path and no git url")
	}
	if !strings.Contains(err.Error(), "neither a local path nor a git url") {
		t.Fatalf("error = %v, want it to name the missing source", err)
	}
}

// A missing local path with a git url is cloned by the factory (as v1 did) and then used as the shared source; a
// re-prepare reuses the clone.
func TestGitPreparerClonesMissingLocalPathFromGitURL(t *testing.T) {
	url, commit := bareRemote(t)
	src := filepath.Join(t.TempDir(), "repos", "controlplane")
	p := &GitPreparer{Root: t.TempDir()}
	req := Request{Namespace: "default", WorkItem: "item-1", Repository: repository.Repository{
		Name: "controlplane", LocalPath: src, GitURL: url, DefaultBranch: "main",
	}}

	prepared, err := p.Prepare(context.Background(), req)
	if err != nil {
		t.Fatalf("prepare: %v", err)
	}
	if prepared.BaseCommit != commit {
		t.Fatalf("base = %q, want %q", prepared.BaseCommit, commit)
	}
	if _, err := os.Stat(filepath.Join(src, ".git")); err != nil {
		t.Fatalf("source clone missing: %v", err)
	}
	if _, err := p.Prepare(context.Background(), req); err != nil {
		t.Fatalf("re-prepare: %v", err)
	}
}

// A missing local path without a git url fails clearly; a non-empty non-git directory is never cloned over.
func TestGitPreparerMissingLocalPathWithoutURLAndNonEmptyDir(t *testing.T) {
	p := &GitPreparer{Root: t.TempDir()}
	missing := filepath.Join(t.TempDir(), "nope")
	_, err := p.Prepare(context.Background(), Request{Repository: repository.Repository{Name: "r", LocalPath: missing}})
	if err == nil || !strings.Contains(err.Error(), "no git url") {
		t.Fatalf("err = %v, want a no-git-url error", err)
	}

	url, _ := bareRemote(t)
	dirty := t.TempDir()
	if err := os.WriteFile(filepath.Join(dirty, "keep.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = p.Prepare(context.Background(), Request{Repository: repository.Repository{Name: "r", LocalPath: dirty, GitURL: url}})
	if err == nil {
		t.Fatal("prepared over a non-empty non-git directory")
	}
	if _, statErr := os.Stat(filepath.Join(dirty, "keep.txt")); statErr != nil {
		t.Fatalf("existing file touched: %v", statErr)
	}
}

func TestExpandHome(t *testing.T) {
	home, _ := os.UserHomeDir()
	if got, _ := expandHome("~/a/b"); got != filepath.Join(home, "a/b") {
		t.Fatalf("expandHome = %q", got)
	}
	if got, _ := expandHome("/abs/~x"); got != "/abs/~x" {
		t.Fatalf("expandHome changed an absolute path: %q", got)
	}
}

// A pinned commit that the local source clone does not have yet (e.g. a pull request head) is fetched from git.url.
func TestGitPreparerFetchesRefMissingFromLocalSource(t *testing.T) {
	url, _ := bareRemote(t)
	src := filepath.Join(t.TempDir(), "src")
	testGit(t, "", "clone", "-q", url, src)

	// A new commit lands on the remote after the source clone was made.
	work := filepath.Join(t.TempDir(), "work")
	testGit(t, "", "clone", "-q", url, work)
	if err := os.WriteFile(filepath.Join(work, "new.txt"), []byte("new\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	testGit(t, work, "add", "new.txt")
	testGit(t, work, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "-m", "new")
	testGit(t, work, "push", "-q", "origin", "HEAD:refs/pull/1/head")
	newCommit := trim(testGit(t, work, "rev-parse", "HEAD"))

	p := &GitPreparer{Root: t.TempDir()}
	prepared, err := p.Prepare(context.Background(), Request{Namespace: "default", WorkItem: "pr-1", BaseRef: newCommit,
		Repository: repository.Repository{Name: "r", LocalPath: src, GitURL: url}})
	if err != nil {
		t.Fatalf("prepare: %v", err)
	}
	if prepared.BaseCommit != newCommit || prepared.HeadCommit != newCommit {
		t.Fatalf("prepared = %+v, want %q", prepared, newCommit)
	}
}
