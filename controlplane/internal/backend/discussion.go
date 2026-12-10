package backend

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/ron96g/beltwise/controlplane/internal/discussion"
	"github.com/ron96g/beltwise/controlplane/internal/pathseg"
	"github.com/ron96g/beltwise/controlplane/internal/runtime"
)

// The directories OpenCode writes in its working directory: writable binds over the read-only checkout (ADR-0191 §1).
var discussionWritable = []string{".opencode", ".opencode-state", ".factory"}

// BwrapDiscussions launches a discussion host: the data-plane runner in its serve-turns mode inside the same bwrap
// sandbox as a run (ADR-0191 §1), on a fresh checkout of the item's code state mounted read-only at /session. Only
// OpenCode's own directories are writable; the session never exports. It implements discussion.Launcher.
type BwrapDiscussions struct {
	Provider *BwrapProvider
}

// Launch implements discussion.Launcher.
func (b *BwrapDiscussions) Launch(ctx context.Context, spec discussion.Spec, token string) (discussion.Host, error) {
	p := b.Provider
	dir := filepath.Join(p.Root, "discussions", pathseg.Sanitize(spec.Namespace), pathseg.Sanitize(spec.Name)+"-"+strconv.FormatInt(time.Now().UnixNano(), 36))
	code := filepath.Join(dir, "code")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	cleanup := func() { _ = os.RemoveAll(dir) }
	if _, _, err := prepareCheckout(ctx, code, spec.Seeds); err != nil {
		cleanup()
		return nil, err
	}
	// The delivered pieces are written into the checkout before it is bound read-only, so the runner reads them.
	pieces := runtime.RunSpec{Agent: spec.Agent, Skills: spec.Skills, Inputs: spec.Inputs, Repositories: spec.Repositories}
	if err := writeRunPieces(code, pieces, runtime.SandboxProfile{}); err != nil {
		cleanup()
		return nil, err
	}
	mounts := []Mount{{Src: code, Dest: "/session", ReadOnly: true}}
	for _, w := range discussionWritable {
		// The mount point must exist in the read-only checkout; the scratch directory is bound over it.
		if err := os.MkdirAll(filepath.Join(code, w), 0o755); err != nil {
			cleanup()
			return nil, err
		}
		scratch := filepath.Join(dir, "rw", w)
		if err := os.MkdirAll(scratch, 0o755); err != nil {
			cleanup()
			return nil, err
		}
		mounts = append(mounts, Mount{Src: scratch, Dest: "/session/" + w})
	}
	env := map[string]string{
		"FACTORY_MODE":      "discuss",
		"FACTORY_TOKEN":     token,
		"FACTORY_RUN":       spec.Name,
		"FACTORY_SESSION":   "/session",
		"FACTORY_MODEL":     spec.Model,
		"FACTORY_NAMESPACE": spec.Namespace,
		"FACTORY_MAX_STEPS": strconv.Itoa(spec.Agent.Steps),
	}
	sandbox, err := p.sandbox(ctx, spec.Name, spec.Profile, mounts, env)
	if err != nil {
		cleanup()
		return nil, err
	}
	// The host outlives the request that opened it: it is bound to no request context, and stopped by Close.
	cmd := sandbox.Command(p.Node, p.Runner)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		cleanup()
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cleanup()
		return nil, err
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		cleanup()
		return nil, fmt.Errorf("start the discussion host: %w", err)
	}
	waited := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(waited)
	}()
	stop := func() error {
		select {
		case <-waited:
		case <-time.After(3 * time.Second):
			_ = cmd.Process.Kill()
			<-waited
		}
		cleanup()
		return nil
	}
	return discussion.NewStreamHost(stdin, stdout, stop), nil
}
