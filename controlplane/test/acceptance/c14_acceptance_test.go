// Acceptance tests for C14 — readiness checks can build (ADR-0151), in a real bwrap sandbox. Registry:
// acceptance/criteria.yaml.
package acceptance

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ron96g/beltwise/controlplane/internal/backend"
	"github.com/ron96g/beltwise/controlplane/internal/checks"
)

// goModuleMirror is a factory mirror holding a commit of a tiny, dependency-free Go module.
func goModuleMirror(t *testing.T) (root, commit string) {
	t.Helper()
	src := t.TempDir()
	gitRun(t, src, "init", "-q", "-b", "main", ".")
	files := map[string]string{
		"go.mod":  "module example.com/x\n\ngo 1.21\n",
		"main.go": "package main\n\nimport \"fmt\"\n\nfunc main() { fmt.Println(\"built\") }\n",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(src, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	gitRun(t, src, "add", "-A")
	gitRun(t, src, "commit", "-q", "-m", "x")
	commit = strings.TrimSpace(gitRun(t, src, "rev-parse", "HEAD"))
	root = t.TempDir()
	mirror := filepath.Join(root, "run-1")
	gitRun(t, "", "init", "--bare", "-q", mirror)
	gitRun(t, mirror, "fetch", "-q", src, "main")
	return root, commit
}

// goExecutor is the bwrap check executor with the host Go toolchain bound (as the node toolchain is in production).
func goExecutor(t *testing.T, root, cacheRoot string) *checks.BwrapExecutor {
	t.Helper()
	for _, bin := range []string{"bwrap", "git", "go"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s is not available", bin)
		}
	}
	goBin, _ := exec.LookPath("go")
	resolved, err := filepath.EvalSymlinks(goBin)
	if err != nil {
		t.Fatal(err)
	}
	goroot := filepath.Dir(filepath.Dir(resolved))
	return &checks.BwrapExecutor{Root: root, Node: resolved, Binds: []string{goroot}, CacheRoot: cacheRoot}
}

var goProfile = backend.Profile{
	Name: "go-build", NetworkMode: "none",
	Env:    map[string]string{"GOTOOLCHAIN": "local", "GOPROXY": "off", "GOFLAGS": "-mod=mod"},
	Caches: []backend.Cache{{Name: "gomod", Env: "GOMODCACHE"}, {Name: "gobuild", Env: "GOCACHE"}, {Name: "gopath", Env: "GOPATH"}},
}

// AC-C14-2: a Go check that builds and writes outputs into the checkout passes in the real bwrap sandbox (the
// throwaway checkout is writable, HOME and the Go caches are set); the build cache persists and a second check of the
// same profile reuses it; the evidence starts with the effective sandbox settings.
func TestAC_C14_2_AGoCheckBuildsAndReusesTheCache(t *testing.T) {
	root, commit := goModuleMirror(t)
	cacheRoot := t.TempDir()
	exec := goExecutor(t, root, cacheRoot)
	ctx := context.Background()
	res, err := exec.Execute(ctx, checks.Request{Commit: commit, Profile: goProfile,
		Command: `go build ./... && mkdir -p bin && go build -o bin/x . && ./bin/x && test "$HOME" = /tmp && test "$GOCACHE" = /cache/gobuild`})
	if err != nil || !res.Passed {
		t.Fatalf("build check = %+v, %v", res, err)
	}
	if !strings.HasPrefix(res.Log, "=== sandbox: network=none; caches=gomod→GOMODCACHE, gobuild→GOCACHE, gopath→GOPATH ===") || !strings.Contains(res.Log, "built") {
		t.Fatalf("evidence = %q", res.Log)
	}
	entries, _ := os.ReadDir(filepath.Join(cacheRoot, "go-build", "gobuild"))
	if len(entries) == 0 {
		t.Fatal("the build cache is empty after a build")
	}
	res, err = exec.Execute(ctx, checks.Request{Commit: commit, Profile: goProfile, Command: `test -n "$(ls "$GOCACHE")" && go build ./...`})
	if err != nil || !res.Passed {
		t.Fatalf("the second check did not see the cache: %+v, %v", res, err)
	}
	// The candidate commit is untouched: a fresh checkout has no bin/.
	res, _ = exec.Execute(ctx, checks.Request{Commit: commit, Profile: goProfile, Command: `test ! -e bin`})
	if !res.Passed {
		t.Fatalf("a check's outputs leaked into the next checkout: %+v", res)
	}
}

// AC-C14-3: a `network: none` profile has no network (only loopback); an allowlist profile that accepts weaker
// isolation shares the host network and says the allowlist is not enforced locally.
func TestAC_C14_3_NetworkFollowsTheProfile(t *testing.T) {
	root, commit := goModuleMirror(t)
	exec := goExecutor(t, root, t.TempDir())
	ctx := context.Background()
	onlyLoopback := `test "$(grep -c : /proc/net/dev)" -eq 1`
	res, err := exec.Execute(ctx, checks.Request{Commit: commit, Profile: backend.Profile{NetworkMode: "none"}, Command: onlyLoopback})
	if err != nil || !res.Passed {
		t.Fatalf("network none: %+v, %v", res, err)
	}
	host, _ := os.ReadFile("/proc/net/dev")
	if strings.Count(string(host), ":") <= 1 {
		t.Skip("the host has no network interface besides loopback")
	}
	res, err = exec.Execute(ctx, checks.Request{Commit: commit, Command: "! " + onlyLoopback,
		Profile: backend.Profile{NetworkMode: "allowlist", AcceptWeakerIsolation: true}})
	if err != nil || !res.Passed || !strings.Contains(res.Log, "allowlist is not enforced by the local bwrap runtime") {
		t.Fatalf("allowlist: %+v, %v", res, err)
	}
}
