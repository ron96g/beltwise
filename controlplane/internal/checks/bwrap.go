package checks

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"github.com/ron96g/beltwise/controlplane/internal/backend"
	"github.com/ron96g/beltwise/controlplane/internal/gitx"
	"github.com/ron96g/beltwise/controlplane/internal/ingest"
)

// maxLogBytes bounds the captured output stored as evidence; a longer log is clipped and marked.
const maxLogBytes = 8 * 1024

// BwrapExecutor runs a check inside a bubblewrap sandbox, from a throwaway checkout of a factory-owned bare mirror.
//
// It never runs in the agent's workspace and never on the host (AGENTS.md rule 18, ADR-0103 §2): it locates the mirror
// that holds the candidate commit, materializes the commit into a throwaway checkout, binds it **writable** at
// /candidate (a build writes outputs; the checkout is discarded after the check and the mirror — the candidate commit —
// is never mounted, so a check still cannot change the commit; ADR-0151), and runs the command with the profile's
// caches and network (ADR-0151) and no control socket.
//
// It carries the same toolchain the repository's commands need as the run sandbox does (ADR-0126): the node binary's
// directory is on PATH and its toolchain prefix is bound read-only, and the resolved SandboxProfile's plain `env` is
// applied — so a check that invokes the repository's language runtime finds it, instead of failing with `not found`.
type BwrapExecutor struct {
	// Root is the ingest/mirror root the factory-owned bare mirrors live under.
	Root string
	// Node is the absolute path to the node binary. Its directory joins PATH and its toolchain prefix is bound into
	// the sandbox, exactly as the run sandbox does (ADR-0126). Empty means only the system PATH is available.
	Node string
	// Binds are extra read-only host paths bound into the sandbox (the node toolchain prefix), as the run sandbox does.
	Binds []string
	// CacheRoot is the factory-owned root of the profiles' persistent caches (ADR-0151); empty disables caches.
	CacheRoot string
}

// Execute locates the mirror, materializes the commit, runs the command in the sandbox and returns the verdict.
func (e *BwrapExecutor) Execute(ctx context.Context, req Request) (Result, error) {
	if req.Commit == "" {
		return Result{}, errors.New("check has no candidate commit")
	}
	mirror, err := ingest.Locate(ctx, e.Root, req.Commit)
	if err != nil {
		return Result{}, err
	}
	checkout, err := e.materialize(ctx, mirror, req.Commit)
	if err != nil {
		return Result{}, err
	}
	defer e.cleanup(ctx, mirror, checkout)

	runCtx := ctx
	if req.TimeoutSeconds > 0 {
		var cancel context.CancelFunc
		runCtx, cancel = context.WithTimeout(ctx, time.Duration(req.TimeoutSeconds)*time.Second)
		defer cancel()
	}

	profile := req.Profile
	if profile.Env == nil {
		profile.Env = req.Env
	}
	applied, err := backend.Apply(profile, e.CacheRoot, true)
	if err != nil {
		return Result{}, err
	}
	env := e.env(applied.Env)
	// The profile's declared tools are provisioned (once, in a sandbox of the profile) and put on PATH (ADR-0154).
	tools := backend.EnsureTools(ctx, backend.ToolEnv{CacheRoot: e.CacheRoot, Path: env["PATH"], Binds: e.Binds}, profile)
	env["PATH"] = applied.Path(env["PATH"])
	sandbox := backend.BwrapSandbox{
		Mounts:   append(e.mounts(checkout), applied.Mounts...),
		Env:      env,
		ShareNet: applied.ShareNet,
	}
	cmd := sandbox.CommandContext(runCtx, "sh", "-c", "cd /candidate && "+req.Command)
	// The output goes to the evidence buffer and, as it is produced, to the live log (ADR-0152).
	var buf bytes.Buffer
	var sink io.Writer = &buf
	// bwrap records its own isolation class, so evidence stays comparable with pod-backed checks (ADR-0198 §5).
	header := applied.Header() + "\n=== sandbox isolation: bwrap ==="
	if h := tools.Header(); h != "" {
		header += "\n" + h
	}
	for _, n := range req.Notes {
		header += "\n" + n
	}
	if req.Live != nil {
		_, _ = io.WriteString(req.Live, header+"\n")
		sink = io.MultiWriter(&buf, req.Live)
	}
	sw := &syncWriter{w: sink}
	cmd.Stdout, cmd.Stderr = sw, sw
	runErr := cmd.Run()
	out := buf.Bytes()
	// The evidence starts with the effective sandbox settings, so a failure caused by them is visible (ADR-0151).
	log := clip(header + "\n" + string(out))

	res, err := e.verdict(runCtx, runErr, req, log, tools.Failure())
	res.IsolationClass = "bwrap"
	return res, err
}

// verdict turns the sandbox's exit into the check's result.
func (e *BwrapExecutor) verdict(runCtx context.Context, runErr error, req Request, log, toolFailure string) (Result, error) {
	if runErr == nil {
		return Result{Passed: true, ExitCode: 0, Log: log, ToolFailure: toolFailure}, nil
	}
	if runCtx.Err() != nil || errors.Is(runErr, context.DeadlineExceeded) {
		return Result{
			Passed:      false,
			ExitCode:    -1,
			Log:         appendNote(log, fmt.Sprintf("check timed out after %ds", req.TimeoutSeconds)),
			ToolFailure: toolFailure,
		}, nil
	}
	var exitErr *exec.ExitError
	if errors.As(runErr, &exitErr) {
		return Result{Passed: false, ExitCode: exitErr.ExitCode(), Log: log, ToolFailure: toolFailure}, nil
	}
	return Result{}, fmt.Errorf("run check: %w", runErr)
}

// mounts is the sandbox's mounts: the throwaway candidate checkout writable, plus the toolchain binds the run sandbox
// also uses (ADR-0126). ADR-0080 §6's intent — a check can never change the candidate commit — holds: the checkout is a
// discarded copy and the mirror holding the commit is not mounted (ADR-0151).
func (e *BwrapExecutor) mounts(checkout string) []backend.Mount {
	mounts := []backend.Mount{{Src: checkout, Dest: "/candidate"}}
	for _, bind := range e.Binds {
		mounts = append(mounts, backend.Mount{Src: bind, Dest: bind, ReadOnly: true})
	}
	return mounts
}

// env is the sandbox's complete environment: the system PATH plus the node binary's directory (so a check that needs the
// repository's language runtime finds it, as the run sandbox does — ADR-0126), then the resolved SandboxProfile's plain
// `env` on top (ADR-0116 §3). Never secrets (rule 16).
func (e *BwrapExecutor) env(profileEnv map[string]string) map[string]string {
	env := map[string]string{"PATH": "/usr/bin:/bin"}
	if e.Node != "" {
		env["PATH"] += ":" + filepath.Dir(e.Node)
	}
	for k, v := range profileEnv {
		env[k] = v
	}
	return env
}

// materialize adds a throwaway, detached checkout of the commit from the mirror's own object store. It is never the
// source or the agent's workspace.
func (e *BwrapExecutor) materialize(ctx context.Context, mirror, commit string) (string, error) {
	dir, err := os.MkdirTemp("", "factory-check-")
	if err != nil {
		return "", err
	}
	if _, err := gitx.Run(ctx, "", "--git-dir="+mirror, "worktree", "add", "--detach", dir, commit); err != nil {
		_ = os.RemoveAll(dir)
		return "", fmt.Errorf("materialize commit %s from %s: %w", commit, mirror, err)
	}
	return dir, nil
}

// cleanup removes the throwaway checkout and its worktree registration.
func (e *BwrapExecutor) cleanup(ctx context.Context, mirror, checkout string) {
	_, _ = gitx.Run(ctx, "", "--git-dir="+mirror, "worktree", "remove", "--force", checkout)
	_ = os.RemoveAll(checkout)
}

// clip bounds the captured log and marks a truncation, so evidence stays a bounded size.
func clip(log string) string {
	if len(log) <= maxLogBytes {
		return log
	}
	return log[:maxLogBytes] + fmt.Sprintf("\n[log truncated at %d bytes]", maxLogBytes)
}

// appendNote appends a note to a (possibly empty) log.
func appendNote(log, note string) string {
	if log == "" {
		return note
	}
	return log + "\n" + note
}

// syncWriter serializes the command's stdout and stderr into one stream.
type syncWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (s *syncWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.w.Write(p)
}
