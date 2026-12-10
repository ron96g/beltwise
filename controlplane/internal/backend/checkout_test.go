package backend

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ron96g/beltwise/controlplane/internal/ingest"
	"github.com/ron96g/beltwise/controlplane/internal/runtime"
)

// gitAt runs git in dir with a scrubbed, non-interactive environment and returns its trimmed output.
func gitAt(t *testing.T, dir string, args ...string) string {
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
	return strings.TrimSpace(string(out))
}

// sharedSeedRepo creates a source repository with one commit and a `--shared --no-checkout` clone of it at the pinned
// commit — exactly the shape the factory's GitPreparer pins (ADR-0102 §2). It returns the seed path and commit.
func sharedSeedRepo(t *testing.T) (string, string) {
	t.Helper()
	src := t.TempDir()
	gitAt(t, src, "init", "-q", "-b", "main", ".")
	if err := os.WriteFile(filepath.Join(src, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitAt(t, src, "add", "-A")
	gitAt(t, src, "-c", "user.email=t@example.com", "-c", "user.name=test", "commit", "-q", "-m", "init")
	commit := gitAt(t, src, "rev-parse", "HEAD")

	seed := filepath.Join(t.TempDir(), "seed")
	gitAt(t, "", "clone", "--shared", "--no-checkout", src, seed)
	gitAt(t, seed, "checkout", "--detach", commit)
	return seed, commit
}

// TestPrepareCheckoutMaterializesASelfContainedWorkTree proves the run's working tree is a fresh, self-contained git
// checkout of the pinned seed at the pinned commit: its own object store (no borrowed alternates) and no remote, so it
// works inside the sandbox with no reference back to the factory's checkout (ADR-0121, rule 16/19).
func TestPrepareCheckoutMaterializesASelfContainedWorkTree(t *testing.T) {
	seed, commit := sharedSeedRepo(t)
	dir := filepath.Join(t.TempDir(), "run")

	repo, base, err := prepareCheckout(context.Background(), dir, []runtime.Seed{{Repository: "repo-a", Commit: commit, Path: seed}})
	if err != nil {
		t.Fatalf("prepare checkout: %v", err)
	}
	if repo != "repo-a" {
		t.Fatalf("primary repository = %q, want repo-a", repo)
	}
	if base != commit {
		t.Fatalf("base commit = %q, want the pinned commit %q", base, commit)
	}
	if head := gitAt(t, dir, "rev-parse", "HEAD"); head != commit {
		t.Fatalf("checkout HEAD = %q, want the pinned commit %q", head, commit)
	}
	if _, err := os.Stat(filepath.Join(dir, "README.md")); err != nil {
		t.Fatalf("the checkout is missing the pinned file: %v", err)
	}
	if remotes := gitAt(t, dir, "remote"); remotes != "" {
		t.Fatalf("the checkout has a remote (%q); it must be self-contained", remotes)
	}
	if _, err := os.Stat(filepath.Join(dir, ".git", "objects", "info", "alternates")); !os.IsNotExist(err) {
		t.Fatalf("the checkout borrows objects from the seed (alternates present, err=%v)", err)
	}
}

// TestPrepareCheckoutWithoutASeedYieldsAnEmptyWorkingTree proves a run with no pinned code state gets an empty working
// tree and no primary repository, so a run without code never sees stale content (ADR-0102 §4).
func TestPrepareCheckoutWithoutASeedYieldsAnEmptyWorkingTree(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "run")
	repo, base, err := prepareCheckout(context.Background(), dir, []runtime.Seed{{Repository: "no-path"}})
	if err != nil {
		t.Fatalf("prepare checkout: %v", err)
	}
	if repo != "" || base != "" {
		t.Fatalf("primary repository/base = %q/%q, want empty", repo, base)
	}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		t.Fatalf("the working tree directory was not created: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".git")); !os.IsNotExist(err) {
		t.Fatalf("a run with no seed must not get a git checkout (err=%v)", err)
	}
}

// TestPrepareCheckoutFromTheMirrorAtTheCandidate proves a run whose seed is a factory mirror — a later run, seeded at
// the item's candidate commit (ADR-0127) — gets a writable, self-contained checkout of the candidate: the objects come
// from the bare mirror the export was ingested into, the file the implementer added is present, and there is still no
// remote and no borrowed alternates. (AC-C6-5.)
func TestPrepareCheckoutFromTheMirrorAtTheCandidate(t *testing.T) {
	src := t.TempDir()
	gitAt(t, src, "init", "-q", "-b", "main", ".")
	if err := os.WriteFile(filepath.Join(src, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitAt(t, src, "add", "-A")
	gitAt(t, src, "-c", "user.email=t@example.com", "-c", "user.name=test", "commit", "-q", "-m", "base")
	if err := os.WriteFile(filepath.Join(src, "NOTES.md"), []byte("the implementer's change\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitAt(t, src, "add", "-A")
	gitAt(t, src, "-c", "user.email=t@example.com", "-c", "user.name=test", "commit", "-q", "-m", "implement")
	candidate := gitAt(t, src, "rev-parse", "HEAD")

	bundle := filepath.Join(t.TempDir(), "export.bundle")
	gitAt(t, src, "bundle", "create", "-q", bundle, "refs/heads/main")

	// Ingest the implementation into a factory-owned bare mirror, then locate it (the two halves of ADR-0127).
	mirrors := &ingest.GitBundleIngest{Root: t.TempDir()}
	if got, err := mirrors.Ingest(context.Background(), "run-1", runtime.Export{Path: bundle, Ref: "refs/heads/main"}); err != nil || got != candidate {
		t.Fatalf("ingest = %q, %v; want %q", got, err, candidate)
	}
	mirror, err := mirrors.Locate(context.Background(), candidate)
	if err != nil {
		t.Fatalf("locate the mirror holding the candidate: %v", err)
	}

	dir := filepath.Join(t.TempDir(), "run")
	repo, base, err := prepareCheckout(context.Background(), dir, []runtime.Seed{{Repository: "repo-a", Commit: candidate, Path: mirror}})
	if err != nil {
		t.Fatalf("prepare checkout: %v", err)
	}
	if repo != "repo-a" || base != candidate {
		t.Fatalf("repo/base = %q/%q, want repo-a/%q", repo, base, candidate)
	}
	if head := gitAt(t, dir, "rev-parse", "HEAD"); head != candidate {
		t.Fatalf("checkout HEAD = %q, want the candidate %q", head, candidate)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "NOTES.md")); err != nil || string(got) != "the implementer's change\n" {
		t.Fatalf("the checkout is missing the implementer's change (err=%v, content=%q)", err, got)
	}
	if remotes := gitAt(t, dir, "remote"); remotes != "" {
		t.Fatalf("the checkout has a remote (%q); it must be self-contained", remotes)
	}
	if _, err := os.Stat(filepath.Join(dir, ".git", "objects", "info", "alternates")); !os.IsNotExist(err) {
		t.Fatalf("the checkout borrows objects from the mirror (alternates present, err=%v)", err)
	}
}
