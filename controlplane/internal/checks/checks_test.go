package checks

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func requireBwrap(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("bwrap"); err != nil {
		t.Skip("bwrap is not available; skipping the check executor test")
	}
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not available; skipping the check executor test")
	}
}

func testGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	if dir != "" {
		cmd.Dir = dir
	}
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

// mirrorWithCommit creates a source repository with a known marker file and a factory-owned bare mirror that holds its
// commit, returning the mirror root and the commit.
func mirrorWithCommit(t *testing.T) (root, commit string) {
	t.Helper()
	src := t.TempDir()
	testGit(t, src, "init", "-q", "-b", "main", ".")
	if err := os.WriteFile(filepath.Join(src, "README.md"), []byte("MARKER-42\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	testGit(t, src, "add", "-A")
	testGit(t, src, "-c", "user.email=t@example.com", "-c", "user.name=t", "commit", "-q", "-m", "init")
	commit = trim(testGit(t, src, "rev-parse", "HEAD"))

	root = t.TempDir()
	mirror := filepath.Join(root, "run-1")
	testGit(t, "", "init", "--bare", "-q", mirror)
	testGit(t, mirror, "fetch", "-q", src, "main")
	return root, commit
}

func TestBwrapExecutorRunsFromThePinnedCommit(t *testing.T) {
	requireBwrap(t)
	root, commit := mirrorWithCommit(t)

	res, err := (&BwrapExecutor{Root: root}).Execute(context.Background(), Request{
		Commit:  commit,
		Command: "grep -q MARKER-42 README.md && echo verified",
	})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if !res.Passed || res.ExitCode != 0 {
		t.Fatalf("result = %+v, want pass with exit 0", res)
	}
	if !strings.Contains(res.Log, "verified") {
		t.Fatalf("log = %q, want the captured output", res.Log)
	}
}

func TestBwrapExecutorFailingCommandIsAFailure(t *testing.T) {
	requireBwrap(t)
	root, commit := mirrorWithCommit(t)

	res, err := (&BwrapExecutor{Root: root}).Execute(context.Background(), Request{
		Commit:  commit,
		Command: "echo boom >&2; exit 3",
	})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if res.Passed {
		t.Fatalf("result = %+v, want a failure", res)
	}
	if res.ExitCode != 3 {
		t.Fatalf("exit code = %d, want 3", res.ExitCode)
	}
	if !strings.Contains(res.Log, "boom") {
		t.Fatalf("log = %q, want the captured stderr", res.Log)
	}
}

func TestBwrapExecutorUnknownCommitIsAnError(t *testing.T) {
	requireBwrap(t)
	root, _ := mirrorWithCommit(t)

	_, err := (&BwrapExecutor{Root: root}).Execute(context.Background(), Request{
		Commit:  "0000000000000000000000000000000000000000",
		Command: "true",
	})
	if err == nil {
		t.Fatal("expected an error for a commit not present in any mirror")
	}
}

func TestBwrapExecutorTimesOut(t *testing.T) {
	requireBwrap(t)
	root, commit := mirrorWithCommit(t)

	res, err := (&BwrapExecutor{Root: root}).Execute(context.Background(), Request{
		Commit:         commit,
		Command:        "sleep 30",
		TimeoutSeconds: 1,
	})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if res.Passed {
		t.Fatalf("result = %+v, want a timeout failure", res)
	}
	if !strings.Contains(res.Log, "timed out") {
		t.Fatalf("log = %q, want a timeout note", res.Log)
	}
}

// TestBwrapExecutorEnvHasTheToolchainAndProfileValues proves the sandbox's environment: the node binary's directory is
// on PATH (so a check that needs the repository's language runtime finds it) and the resolved profile's plain env is
// applied on top (ADR-0126). It needs no sandbox: env is the pure builder.
func TestBwrapExecutorEnvHasTheToolchainAndProfileValues(t *testing.T) {
	e := &BwrapExecutor{Node: "/opt/node/bin/node"}
	env := e.env(map[string]string{"GOTOOLCHAIN": "go1.26.11", "GOPROXY": "off"})
	if !strings.Contains(env["PATH"], "/opt/node/bin") {
		t.Fatalf("PATH = %q, want the node binary's directory on it", env["PATH"])
	}
	if env["GOTOOLCHAIN"] != "go1.26.11" || env["GOPROXY"] != "off" {
		t.Fatalf("env = %+v, want the profile's plain values applied", env)
	}

	// With no node the PATH is the system default, never a broken trailing separator.
	if plain := (&BwrapExecutor{}).env(nil); plain["PATH"] != "/usr/bin:/bin" {
		t.Fatalf("PATH = %q, want the system default when no node is configured", plain["PATH"])
	}
}

// TestBwrapExecutorMountsBindTheToolchainReadOnly proves the throwaway checkout is writable (a build writes outputs;
// the mirror holding the commit is never mounted, ADR-0151) and the toolchain binds are read-only.
func TestBwrapExecutorMountsBindTheToolchainReadOnly(t *testing.T) {
	e := &BwrapExecutor{Binds: []string{"/opt/node/bin", "/opt/node"}}
	mounts := e.mounts("/tmp/checkout")
	if len(mounts) != 3 || mounts[0].Src != "/tmp/checkout" || mounts[0].Dest != "/candidate" || mounts[0].ReadOnly {
		t.Fatalf("mounts = %+v, want the throwaway checkout mounted writable at /candidate", mounts)
	}
	for _, m := range mounts[1:] {
		if !m.ReadOnly {
			t.Fatalf("bind %+v is writable; the toolchain is bound read-only", m)
		}
	}
}

func TestFakeExecutorRecordsRequests(t *testing.T) {
	f := &FakeExecutor{Result: &Result{Passed: false, ExitCode: 2, Log: "nope"}}
	res, err := f.Execute(context.Background(), Request{Commit: "abc", Command: "make test", TimeoutSeconds: 5})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if res.ExitCode != 2 || res.Passed {
		t.Fatalf("result = %+v, want the scripted failure", res)
	}
	reqs := f.Requests()
	if len(reqs) != 1 || reqs[0].Commit != "abc" || reqs[0].Command != "make test" || reqs[0].TimeoutSeconds != 5 {
		t.Fatalf("requests = %+v", reqs)
	}
}

// liveRecorder notes when each chunk arrived.
type liveRecorder struct {
	mu     sync.Mutex
	chunks []string
}

func (l *liveRecorder) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.chunks = append(l.chunks, string(p))
	return len(p), nil
}

func (l *liveRecorder) text() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.chunks, "")
}

// AC-M36-4: the bwrap executor streams the command's output to the live writer while it runs (the first line is there
// before the command ends) and the evidence still holds the whole bounded log.
func TestBwrapExecutorStreamsLiveOutput(t *testing.T) {
	requireBwrap(t)
	root, commit := mirrorWithCommit(t)
	live := &liveRecorder{}
	done := make(chan Result, 1)
	go func() {
		res, _ := (&BwrapExecutor{Root: root}).Execute(context.Background(), Request{Commit: commit, Command: "echo first; sleep 2; echo second", Live: live})
		done <- res
	}()
	deadline := time.Now().Add(1500 * time.Millisecond)
	for time.Now().Before(deadline) && !strings.Contains(live.text(), "first") {
		time.Sleep(20 * time.Millisecond)
	}
	if !strings.Contains(live.text(), "first") || strings.Contains(live.text(), "second") {
		t.Fatalf("live output before the end = %q", live.text())
	}
	res := <-done
	if !res.Passed || !strings.Contains(res.Log, "first\nsecond") || !strings.HasPrefix(live.text(), "=== sandbox:") {
		t.Fatalf("result = %+v live = %q", res, live.text())
	}
}
