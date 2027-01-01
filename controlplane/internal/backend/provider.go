package backend

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"strconv"
	"strings"
	"sync"
	"syscall"

	"github.com/ron96g/beltwise/controlplane/internal/pathseg"
	"github.com/ron96g/beltwise/controlplane/internal/runtime"
)

// BwrapProvider implements runtime.Provider on bubblewrap. Each session is a directory; each run is a bwrap process
// running the TypeScript runner, with a fresh workspace and its own sandbox (ADR-0079, ADR-0080).
//
// Run state is derived from disk, not from memory, so a control-plane restart reattaches: a run that already produced
// a result is observed from its `result.json` and never re-executed, and an in-flight run whose process did not
// survive (the sandbox uses --die-with-parent) is reported `interrupted` rather than silently duplicated.
type BwrapProvider struct {
	Root   string   // session directories
	Runner string   // absolute path to the data-plane runner
	Node   string   // absolute path to the node binary
	Socket string   // control socket (model proxy + tool surface)
	Binds  []string // extra read-only host paths (the node toolchain)
	// CacheRoot is the profiles' persistent cache root (ADR-0151), shared with the check sandbox; empty disables caches.
	CacheRoot string

	mu       sync.Mutex
	sessions map[string]*bwrapSession
}

// NewBwrapProvider returns a provider rooted at root.
func NewBwrapProvider(root, runner, node, socket string, binds []string) *BwrapProvider {
	return &BwrapProvider{
		Root: root, Runner: runner, Node: node, Socket: socket, Binds: binds,
		sessions: map[string]*bwrapSession{},
	}
}

// Create provisions (or reattaches to) the session for an item. Idempotent per work item.
func (p *BwrapProvider) Create(_ context.Context, spec runtime.SessionSpec) (runtime.Session, error) {
	key := spec.Namespace + "/" + spec.WorkItem
	p.mu.Lock()
	defer p.mu.Unlock()
	if s, ok := p.sessions[key]; ok {
		return s, nil
	}
	dir := filepath.Join(p.Root, pathseg.Sanitize(spec.Namespace), pathseg.Sanitize(spec.WorkItem))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	s := &bwrapSession{provider: p, dir: dir, status: runtime.SessionReady, runs: map[string]*bwrapRun{}, profile: spec.Profile}
	p.sessions[key] = s
	return s, nil
}

type bwrapSession struct {
	provider *BwrapProvider
	dir      string
	status   runtime.SessionStatus
	runs     map[string]*bwrapRun
	// profile is the resolved SandboxProfile the session applies to every run it starts (ADR-0116 §3).
	profile runtime.SandboxProfile
}

func (s *bwrapSession) Status(context.Context) (runtime.SessionStatus, error) { return s.status, nil }

// StartRun launches the runner in a sandbox, or reattaches to a run already on disk. Idempotent per run name.
func (s *bwrapSession) StartRun(ctx context.Context, spec runtime.RunSpec, secrets runtime.Secrets) (runtime.Run, error) {
	s.provider.mu.Lock()
	defer s.provider.mu.Unlock()
	if r, ok := s.runs[spec.Run]; ok {
		if r.uid == spec.RunUID {
			return r, nil
		}
		// A handle of a previous AgentRun with the same name: stop it and forget it (ADR-0133 §8).
		_ = r.Cancel(ctx)
		delete(s.runs, spec.Run)
	}
	runDir := filepath.Join(s.dir, pathseg.Sanitize(spec.Run))
	// A run directory left by a previous AgentRun of the same name (a re-created item) is stale: discard it, so the new
	// run never inherits its result or reports it "interrupted". A directory of this run is reattached below.
	if _, err := os.Stat(runDir); err == nil && readUID(runDir) != spec.RunUID {
		if err := os.RemoveAll(runDir); err != nil {
			return nil, err
		}
		_ = os.Remove(runDir + uidSuffix)
	}

	// Reattach: a previous control-plane process created this run directory. Do not re-execute it.
	if _, err := os.Stat(runDir); err == nil {
		r := &bwrapRun{runDir: runDir, uid: spec.RunUID}
		s.runs[spec.Run] = r
		return r, nil
	}

	// Prepare the run in a staging directory and rename it into place, so a run directory exists only once it is fully
	// prepared (a crash mid-preparation is retried on the next reconcile, never mistaken for a finished run — rule 6).
	staging := runDir + ".building"
	if err := os.RemoveAll(staging); err != nil {
		return nil, err
	}
	repository, baseCommit, err := prepareCheckout(ctx, staging, spec.Seeds)
	if err != nil {
		_ = os.RemoveAll(staging)
		return nil, err
	}
	// Deliver the resolved job pieces to the run directory, so the data plane materializes them (ADR-0118 §8).
	if err := writeRunPieces(staging, spec, s.profile); err != nil {
		_ = os.RemoveAll(staging)
		return nil, err
	}
	// The owner's UID is recorded beside (not inside) the run directory, which the sandbox mounts writable.
	if err := os.WriteFile(runDir+uidSuffix, []byte(spec.RunUID), 0o644); err != nil {
		_ = os.RemoveAll(staging)
		return nil, err
	}
	if err := os.Rename(staging, runDir); err != nil {
		_ = os.RemoveAll(staging)
		return nil, err
	}

	env := map[string]string{
		"FACTORY_TOKEN":   secrets.ToolToken,
		"FACTORY_RUN":     spec.Run,
		"FACTORY_SESSION": "/session",
		"FACTORY_MODEL":   spec.Model.Name,
		"FACTORY_TASK":    spec.Task.User,
		// The run's budget and namespace, so the data plane can build the run job it executes (ADR-0118 §8).
		"FACTORY_NAMESPACE":   spec.Namespace,
		"FACTORY_MAX_STEPS":   strconv.Itoa(int(spec.MaxSteps)),
		"FACTORY_TTL_SECONDS": strconv.Itoa(int(spec.TTLSeconds)),
	}
	// The Unit id the run implements, when the run is a Unit attempt (ADR-0114 §2), so the runner can report it.
	if spec.Unit != "" {
		env["FACTORY_UNIT"] = spec.Unit
	}
	// The primary repository the run works on, so the runner can report what its working tree is (ADR-0121), and the
	// commit its checkout started at, so its export is the change relative to the base (ADR-0122 §2).
	if repository != "" {
		env["FACTORY_REPOSITORY"] = repository
		env["FACTORY_BASE_COMMIT"] = baseCommit
	}
	// The run's working tree is a writable checkout of the primary repository at its pinned commit, mounted read-write
	// at /session (ADR-0121); the read-only /workspace/<repository> mount of ADR-0102 §4 is replaced.
	sandbox, err := s.provider.sandbox(ctx, spec.Run, s.profile, []Mount{{Src: runDir, Dest: "/session"}}, env)
	if err != nil {
		return nil, err
	}
	cmd := sandbox.Command(s.provider.Node, s.provider.Runner)
	cmd.Stdout = os.Stderr
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	// The pid is what lets a restarted control plane tell a live run from an interrupted one.
	_ = os.WriteFile(filepath.Join(runDir, "pid"), []byte(strconv.Itoa(cmd.Process.Pid)), 0o644)

	r := &bwrapRun{runDir: runDir, cmd: cmd, uid: spec.RunUID}
	go func() {
		_ = cmd.Wait()
		r.mu.Lock()
		r.exited = true
		r.mu.Unlock()
	}()
	s.runs[spec.Run] = r
	return r, nil
}

// sandbox is the sandbox a runner process starts in — an agent run's or a discussion's (ADR-0191 §1): the session
// mounts, the runner package and the node toolchain read-only, the control socket, and the resolved profile's env,
// caches and tools exactly as in the check sandbox (ADR-0151, ADR-0154). It never gets network: the runner reaches the
// factory over the socket only. env holds the caller's fixed job pieces; the fixed process environment is added here.
func (p *BwrapProvider) sandbox(ctx context.Context, name string, sp runtime.SandboxProfile, sessionMounts []Mount, env map[string]string) (BwrapSandbox, error) {
	runnerDir := filepath.Dir(p.Runner)
	mounts := append([]Mount(nil), sessionMounts...)
	mounts = append(mounts, Mount{Src: runnerDir, Dest: runnerDir, ReadOnly: true})
	for _, bind := range p.Binds {
		mounts = append(mounts, Mount{Src: bind, Dest: bind, ReadOnly: true})
	}
	env["PATH"] = "/usr/bin:/bin:" + filepath.Dir(p.Node)
	env["HOME"] = "/tmp"
	env["LANG"] = "C.UTF-8"
	env["FACTORY_SOCKET"] = "/run/control.sock"
	profile := FromRuntime(sp)
	applied, err := Apply(profile, p.CacheRoot, false)
	if err != nil {
		return BwrapSandbox{}, err
	}
	tools := EnsureTools(ctx, ToolEnv{CacheRoot: p.CacheRoot, Path: env["PATH"], Binds: p.Binds}, profile)
	if f := tools.Failure(); f != "" {
		logf.FromContext(ctx).Info("a profile tool is unavailable to the sandbox", "name", name, "reason", f)
	}
	env["PATH"] = applied.Path(env["PATH"])
	mounts = append(mounts, applied.Mounts...)
	for k, v := range applied.Env {
		if _, fixed := env[k]; !fixed {
			env[k] = v
		}
	}
	return BwrapSandbox{Mounts: mounts, Socket: p.Socket, Env: env}, nil
}

// uidSuffix names the file beside a run directory recording the AgentRun UID it was created for. It sits outside the
// directory the sandbox mounts, so the workload cannot change which AgentRun owns the directory.
const uidSuffix = ".uid"

// readUID returns the AgentRun UID a run directory belongs to ("" when none was recorded).
func readUID(runDir string) string {
	data, err := os.ReadFile(runDir + uidSuffix)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

// ReclaimRun stops a deleted run's process (if this process started it) and removes its session directory and handle
// (ADR-0133 §8). It is idempotent: an absent directory is not an error.
func (p *BwrapProvider) ReclaimRun(ctx context.Context, namespace, workItem, run string) error {
	p.mu.Lock()
	if s, ok := p.sessions[namespace+"/"+workItem]; ok {
		if r, ok := s.runs[run]; ok {
			_ = r.Cancel(ctx)
			delete(s.runs, run)
		}
	}
	p.mu.Unlock()
	dir := filepath.Join(p.Root, pathseg.Sanitize(namespace), pathseg.Sanitize(workItem), pathseg.Sanitize(run))
	if err := os.Remove(dir + uidSuffix); err != nil && !os.IsNotExist(err) {
		return err
	}
	return os.RemoveAll(dir)
}

func (s *bwrapSession) Suspend(context.Context) error {
	s.status = runtime.SessionSuspended
	return nil
}
func (s *bwrapSession) Resume(context.Context) error  { s.status = runtime.SessionReady; return nil }
func (s *bwrapSession) Dispose(context.Context) error { s.status = runtime.SessionFailed; return nil }

type bwrapRun struct {
	runDir string
	uid    string // the AgentRun UID the directory belongs to
	mu     sync.Mutex
	cmd    *exec.Cmd // nil when reattached from disk
	exited bool
}

// Isolation implements runtime.IsolationReporter: bwrap records its own class, so evidence stays comparable (ADR-0198 §5).
func (r *bwrapRun) Isolation() (string, string) { return "bwrap", "" }

// Poll reports the run's outcome: a result on disk wins; otherwise a live process means "not done", and a gone
// process means the run was interrupted.
func (r *bwrapRun) Poll(context.Context) (runtime.RunResult, bool, error) {
	if data, err := os.ReadFile(filepath.Join(r.runDir, "result.json")); err == nil {
		return parseResult(data), true, nil
	}
	r.mu.Lock()
	exited := r.exited
	cmd := r.cmd
	r.mu.Unlock()
	if cmd != nil && !exited {
		return runtime.RunResult{}, false, nil
	}
	if pidAlive(r.runDir) {
		return runtime.RunResult{}, false, nil
	}
	return runtime.RunResult{Status: runtime.RunFailed, Message: "run interrupted", FailureClass: runtime.FailureInfrastructure}, true, nil
}

// Events returns the runtime-reported events the runner wrote.
func (r *bwrapRun) Events(context.Context, int) ([]runtime.Event, error) {
	data, err := os.ReadFile(filepath.Join(r.runDir, "events.jsonl"))
	if err != nil {
		return nil, nil
	}
	var out []runtime.Event
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if line == "" {
			continue
		}
		var e runtime.Event
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			continue
		}
		out = append(out, e)
	}
	return out, nil
}

// Export returns the bundle the runner wrote, or an empty export when the run produced none (a run that changed no code
// still succeeds; the controller ingests nothing and records no exportRef).
func (r *bwrapRun) Export(context.Context) (runtime.Export, error) {
	bundle := filepath.Join(r.runDir, "export.bundle")
	if _, err := os.Stat(bundle); err != nil {
		return runtime.Export{}, nil
	}
	return runtime.Export{Path: bundle, Ref: "HEAD"}, nil
}

// Cancel kills the run's process, if this handle owns it.
func (r *bwrapRun) Cancel(context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cmd != nil && r.cmd.Process != nil {
		_ = r.cmd.Process.Kill()
	}
	return nil
}

func parseResult(data []byte) runtime.RunResult {
	var res struct {
		Status  string `json:"status"`
		Message string `json:"message"`
		// FailureClass is the data plane's classification of a failed run (ADR-0178): infrastructure (the sandbox,
		// backend or provider failed) or agent (the agent did not deliver).
		FailureClass string `json:"failureClass"`
		// Outcome is the structured verdict the run reported in its accepted finish payload (ADR-0117 §3); the
		// controller writes it to status.result.outcome, which a decision/step gate routes on.
		Outcome string          `json:"outcome"`
		Finish  json.RawMessage `json:"finish"`
		// Artifacts are the drafts the run reported; the controller records them as Artifact resources (ADR-0113 §2).
		Artifacts []struct {
			Type    string `json:"type"`
			Format  string `json:"format"`
			Content string `json:"content"`
		} `json:"artifacts"`
	}
	if err := json.Unmarshal(data, &res); err != nil {
		return runtime.RunResult{Status: runtime.RunFailed, Message: "bad result: " + err.Error(), FailureClass: runtime.FailureInfrastructure}
	}
	out := runtime.RunResult{
		Status:       runtime.RunStatus(res.Status),
		Message:      res.Message,
		Outcome:      res.Outcome,
		Finish:       res.Finish,
		FailureClass: res.FailureClass,
	}
	for _, a := range res.Artifacts {
		out.Artifacts = append(out.Artifacts, runtime.Artifact{Type: a.Type, Format: a.Format, Content: a.Content})
	}
	return out
}

// RunPieces are the resolved job pieces the data plane materializes, by file name: the required outputs (ADR-0113 §5),
// the sandbox profile (ADR-0116 §3), and the agent, its subagents, its skills and the stage's inputs (ADR-0118 §8).
// The runner reads them from its session directory as /session/{outputs,profile,agent,subagents,skills,inputs}.json;
// bwrap writes them into the run directory, the kubernetes backend delivers them as a ConfigMap.
func RunPieces(spec runtime.RunSpec, profile runtime.SandboxProfile) (map[string][]byte, error) {
	pieces := map[string]any{}
	if len(spec.Outputs) > 0 {
		pieces["outputs.json"] = spec.Outputs
	}
	if len(spec.Outcomes) > 0 {
		pieces["outcomes.json"] = spec.Outcomes
	}
	if !profile.IsEmpty() {
		pieces["profile.json"] = profile
	}
	if spec.Agent.ID != "" {
		pieces["agent.json"] = spec.Agent
	}
	if len(spec.Subagents) > 0 {
		pieces["subagents.json"] = spec.Subagents
	}
	if len(spec.Skills) > 0 {
		pieces["skills.json"] = spec.Skills
	}
	if len(spec.Inputs) > 0 {
		pieces["inputs.json"] = spec.Inputs
	}
	if len(spec.Repositories) > 0 {
		pieces["repositories.json"] = spec.Repositories
	}
	out := make(map[string][]byte, len(pieces))
	for name, v := range pieces {
		data, err := json.Marshal(v)
		if err != nil {
			return nil, err
		}
		out[name] = data
	}
	return out, nil
}

// writeRunPieces writes the run's job pieces into the run directory the sandbox mounts at /session.
func writeRunPieces(runDir string, spec runtime.RunSpec, profile runtime.SandboxProfile) error {
	pieces, err := RunPieces(spec, profile)
	if err != nil {
		return err
	}
	for name, data := range pieces {
		if err := os.WriteFile(filepath.Join(runDir, name), data, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// pidAlive reports whether the run's recorded process is still running.
func pidAlive(runDir string) bool {
	data, err := os.ReadFile(filepath.Join(runDir, "pid"))
	if err != nil {
		return false
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid <= 0 {
		return false
	}
	err = syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}
