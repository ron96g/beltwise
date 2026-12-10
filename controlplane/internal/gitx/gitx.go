// Package gitx runs git with a hardened, scrubbed environment. It is the one place the factory invokes git, so the
// security posture (no system or global config, no terminal prompts, deterministic locale) is stated once and shared
// by the export ingest, the workspace preparer and the check executor (ADR-0080 §13, AGENTS.md rule 18).
package gitx

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// Run runs git in dir (or the process working directory when dir is empty) with the hardened environment and returns
// its trimmed combined output. On failure the returned error includes git's own output.
func Run(ctx context.Context, dir string, args ...string) (string, error) {
	return RunWithEnv(ctx, dir, nil, args...)
}

// RunWithEnv runs git exactly like Run, with extra environment entries appended (e.g. a credential configuration). The
// extra entries carry material the factory must not log — a token referenced by name — so they are never included in
// an error; only git's own output is (rule 16).
func RunWithEnv(ctx context.Context, dir string, extraEnv []string, args ...string) (string, error) {
	// No automatic gc or maintenance: git would otherwise detach a background process that keeps writing in .git after
	// the command returned (racing a workspace's removal), and the factory never wants host-side housekeeping.
	cmd := exec.CommandContext(ctx, "git", append([]string{"-c", "gc.auto=0", "-c", "maintenance.auto=false"}, args...)...)
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.Env = append(env(), extraEnv...)
	out, err := cmd.CombinedOutput()
	trimmed := strings.TrimSpace(string(out))
	if err != nil {
		return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, trimmed)
	}
	return trimmed, nil
}

// env is the scrubbed environment every git invocation runs with: only PATH, HOME and the operator's proxy settings from
// the process, plus the hardening overrides. Nothing else is inherited, so a git command cannot pick up ambient
// configuration; the proxy variables are network routing set by the operator, not workload-controlled.
func env() []string {
	e := []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + os.Getenv("HOME"),
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=" + os.DevNull,
		"GIT_TERMINAL_PROMPT=0",
		"LC_ALL=C",
		// Only these transports: a remote-helper URL (`ext::<cmd>`) would run a command on the host (rule 18).
		"GIT_ALLOW_PROTOCOL=https:ssh:file",
	}
	for _, k := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "NO_PROXY", "no_proxy", "ALL_PROXY", "all_proxy"} {
		if v, ok := os.LookupEnv(k); ok {
			e = append(e, k+"="+v)
		}
	}
	return e
}

// Checkout detaches dir's work tree at commit. `git checkout --detach` does not accept `--end-of-options`, so the
// commit must be a full object id (hex, as rev-parse prints it): nothing option-like can reach git (rule 18).
func Checkout(ctx context.Context, dir, commit string) error {
	if !IsObjectID(commit) {
		return fmt.Errorf("checkout: %q is not a commit id", commit)
	}
	_, err := Run(ctx, dir, "checkout", "--detach", commit)
	return err
}

// IsObjectID reports whether s is a full SHA-1 or SHA-256 object id.
func IsObjectID(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	for _, r := range s {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}
