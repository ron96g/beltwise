// Package checks executes one repository check against a candidate commit in an isolated sandbox.
//
// The CheckRun controller depends on the Executor port (AGENTS.md rule 1): it runs one command from the factory-owned
// mirror at the exported commit and returns the verdict and the captured output (ADR-0103 §2). The concrete adapter
// (BwrapExecutor) is wired only in the composition root; checks never run in the agent's workspace and never on the
// host (rule 18).
package checks

import (
	"context"
	"io"

	"github.com/ron96g/beltwise/controlplane/internal/backend"
)

// Request is one check execution.
type Request struct {
	// Name and UID identify the CheckRun. A backend that keeps durable per-check state (a check pod, ADR-0187 §6)
	// names it deterministically by them, so a restarted manager reattaches; others ignore them.
	Name string
	UID  string
	// Namespace is the CheckRun's namespace (labels a check pod, so an orphan can be told from a live one).
	Namespace string
	// Commit is the candidate commit to run the check against (a commit in a factory-owned mirror).
	Commit string
	// Command is the shell command to run from the checkout root.
	Command string
	// TimeoutSeconds bounds the wall-clock time; 0 means no timeout.
	TimeoutSeconds int32
	// Env are plain, non-secret values set for the command's process: the resolved SandboxProfile's `env`
	// (ADR-0116 §3, ADR-0126). Never secrets (rule 16). The executor adds the toolchain PATH itself.
	Env map[string]string
	// Profile is the repository's resolved sandbox profile (caches, network; ADR-0151); zero when none.
	Profile backend.Profile
	// Notes are extra evidence-header lines (e.g. the module scope, ADR-0155), written after the sandbox header.
	Notes []string
	// Live, when set, receives the command's output as it is produced (ADR-0152: a running check's log is visible
	// while it runs). The final Result.Log is still the bounded evidence.
	Live io.Writer
}

// Result is the outcome of one check execution.
type Result struct {
	// Passed is true when the command exited zero.
	Passed bool
	// ExitCode is the command's exit code (-1 when it could not run or timed out).
	ExitCode int
	// Log is the captured stdout+stderr, clipped to a bounded size.
	Log string
	// ToolFailure says which of the profile's tools could not be provisioned and why (ADR-0154); "" when none.
	ToolFailure string
	// IsolationClass and RuntimeClass are the isolation the check's sandbox got (ADR-0198 §4); empty when unknown.
	IsolationClass string
	RuntimeClass   string
	// CanaryExempt names the network-canary probes exempted for the check's pod (kind only, ADR-0187 §5).
	CanaryExempt []string
}

// Executor runs one check against a candidate commit. Implementations: BwrapExecutor, FakeExecutor.
type Executor interface {
	Execute(ctx context.Context, req Request) (Result, error)
}

// Reclaimer frees a deleted CheckRun's backend state (its pod, token and files). Optional (ISP): only an executor that
// keeps durable per-check state implements it; the CheckRun controller then holds the CheckRun with a finalizer.
type Reclaimer interface {
	ReclaimCheck(ctx context.Context, name string) error
}

// Poller is an Executor that does not hold the caller for the whole check (optional, ISP): Poll starts the check, or
// observes the one already started for this Request's Name/UID, and reports done once it ended. The CheckRun controller
// prefers it and requeues while not done; BwrapExecutor stays a blocking Executor.
type Poller interface {
	Poll(ctx context.Context, req Request) (Result, bool, error)
}
