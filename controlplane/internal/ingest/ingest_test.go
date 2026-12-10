package ingest

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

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

// TestIngestLandsTheCommitOnAClonableBranch proves an ingested export is not only in `FETCH_HEAD` (what the ingest
// returns) but on a branch, so the mirror can seed a later run's checkout — a clone transfers only `refs/heads/*`
// objects (ADR-0127).
func TestIngestLandsTheCommitOnAClonableBranch(t *testing.T) {
	src := t.TempDir()
	gitAt(t, src, "init", "-q", "-b", "main", ".")
	if err := os.WriteFile(filepath.Join(src, "a.txt"), []byte("a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitAt(t, src, "add", "-A")
	gitAt(t, src, "-c", "user.email=t@example.com", "-c", "user.name=test", "commit", "-q", "-m", "one")
	head := gitAt(t, src, "rev-parse", "HEAD")
	bundle := filepath.Join(t.TempDir(), "export.bundle")
	gitAt(t, src, "bundle", "create", "-q", bundle, "refs/heads/main")

	mirrors := &GitBundleIngest{Root: t.TempDir()}
	commit, err := mirrors.Ingest(context.Background(), "run-1", runtime.Export{Path: bundle, Ref: "refs/heads/main"})
	if err != nil || commit != head {
		t.Fatalf("ingest = %q, %v; want %q", commit, err, head)
	}

	// A clone of the mirror brings the commit (it is reachable from branch `factory`), so a later run can check it out.
	clone := filepath.Join(t.TempDir(), "clone")
	gitAt(t, "", "clone", "--no-local", "--no-checkout", filepath.Join(mirrors.Root, "run-1"), clone)
	gitAt(t, clone, "checkout", "--detach", commit)
	if got := gitAt(t, clone, "rev-parse", "HEAD"); got != head {
		t.Fatalf("cloned HEAD = %q, want %q", got, head)
	}
}

// TestLocateFindsTheMirrorHoldingACommit proves Locate resolves a commit to the mirror that holds it and reports a
// clear error when no mirror does (AC-C6-5, ADR-0127).
func TestLocateFindsTheMirrorHoldingACommit(t *testing.T) {
	src := t.TempDir()
	gitAt(t, src, "init", "-q", "-b", "main", ".")
	if err := os.WriteFile(filepath.Join(src, "a.txt"), []byte("a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitAt(t, src, "add", "-A")
	gitAt(t, src, "-c", "user.email=t@example.com", "-c", "user.name=test", "commit", "-q", "-m", "one")
	head := gitAt(t, src, "rev-parse", "HEAD")
	bundle := filepath.Join(t.TempDir(), "export.bundle")
	gitAt(t, src, "bundle", "create", "-q", bundle, "refs/heads/main")

	mirrors := &GitBundleIngest{Root: t.TempDir()}
	if _, err := mirrors.Ingest(context.Background(), "run-7", runtime.Export{Path: bundle, Ref: "refs/heads/main"}); err != nil {
		t.Fatal(err)
	}

	got, err := mirrors.Locate(context.Background(), head)
	if err != nil {
		t.Fatalf("locate: %v", err)
	}
	if got != filepath.Join(mirrors.Root, "run-7") {
		t.Fatalf("locate = %q, want the run-7 mirror", got)
	}

	if _, err := mirrors.Locate(context.Background(), "0000000000000000000000000000000000000000"); err == nil {
		t.Fatal("expected a clear error for a commit no mirror holds")
	}
}

// AC-C15-3: a run's change is summarized from the real mirror with numstat — files, added and deleted lines and the
// paths (a binary file counts 0 lines) — without reading content.
func TestSummarizeACandidateChange(t *testing.T) {
	src := t.TempDir()
	gitAt(t, src, "init", "-q", "-b", "main", ".")
	write := func(name, body string) {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(src, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(src, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("a.go", "a\nb\nc\n")
	gitAt(t, src, "add", "-A")
	gitAt(t, src, "commit", "-q", "-m", "base")
	base := gitAt(t, src, "rev-parse", "HEAD")
	write("a.go", "a\nB\nc\nd\n")
	write("dir/new file.yaml", "x: 1\n")
	write("logo.bin", "\x00\x01\x02")
	gitAt(t, src, "add", "-A")
	gitAt(t, src, "commit", "-q", "-m", "change")
	head := gitAt(t, src, "rev-parse", "HEAD")
	bundle := filepath.Join(t.TempDir(), "export.bundle")
	gitAt(t, src, "bundle", "create", "-q", bundle, "refs/heads/main")
	mirrors := &GitBundleIngest{Root: t.TempDir()}
	if _, err := mirrors.Ingest(context.Background(), "run-1", runtime.Export{Path: bundle, Ref: "refs/heads/main"}); err != nil {
		t.Fatal(err)
	}
	c, err := mirrors.Summarize(context.Background(), base, head)
	if err != nil {
		t.Fatal(err)
	}
	if c.Files != 3 || c.Added != 3 || c.Deleted != 1 || len(c.Paths) != 3 || c.Paths[1] != "dir/new file.yaml" {
		t.Fatalf("change = %+v", c)
	}
}
