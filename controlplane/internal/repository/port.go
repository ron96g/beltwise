// Package repository resolves a Repository definition to the code it points at and the checks it declares.
//
// A Repository definition has two consumers — workspace preparation (ADR-0102) and checks (ADR-0103) — so the port
// lives here, shared by both. The concrete adapters (K8sResolver, MemoryResolver) are wired only in the composition
// root (AGENTS.md rule 3).
package repository

import (
	"context"
	"time"

	"github.com/ron96g/beltwise/controlplane/internal/credential"
)

// Check is one named command a repository declares under `spec.checks`, run by the automated gate (ADR-0103).
type Check struct {
	// Command is the shell command to run for this check.
	Command string
	// Description says what the check proves (ADR-0147).
	Description string
	// TimeoutMs bounds the check's wall-clock time in milliseconds; 0 means the repository declares no timeout.
	TimeoutMs int
	// Scoped and ScopedCommand: the check follows the module scope (ADR-0155).
	Scoped        bool
	ScopedCommand string
}

// Repository is a resolved Repository definition: where the code comes from, how a workspace is based on it, and the
// checks a plan or gate may ask for.
type Repository struct {
	// Name is the definition's metadata.name.
	Name string
	// LocalPath is the local checkout to fork from (Repository.spec.local.path).
	LocalPath string
	// GitURL is the upstream URL (Repository.spec.git.url). When a local path is absent the workspace preparer clones
	// it (ADR-0102 §6, ADR-0120).
	GitURL string
	// GitCredential is the git credential (Repository.spec.git.secretRef or .auth, namespace = the Repository's); zero
	// for a public remote. The token is resolved (or minted) at clone/push time and never stored (rule 16, ADR-0222).
	GitCredential credential.Ref
	// DefaultBranch is the upstream default branch (Repository.spec.git.defaultBranch).
	DefaultBranch string
	// BaseRef is the ref a workspace is based on (Repository.spec.workspace.baseRef).
	BaseRef string
	// SandboxRef names the default SandboxProfile for agents working on this repository (Repository.spec.sandboxRef).
	SandboxRef string
	// Setup are the workspace setup commands (Repository.spec.workspace.setup); recorded, not executed yet.
	Setup []string
	// Checks are the named commands the repository declares (Repository.spec.checks), keyed by check name.
	Checks map[string]Check
	// ModuleScope is the repository's module-scope policy (Repository.spec.moduleScope, ADR-0155); zero = auto.
	ModuleScope ModuleScope
	// MinScope full widens every check except a Unit's readiness (ADR-0206).
	MinScope string
	// FeedbackBots are the bot logins whose pull request feedback starts a round like a human's
	// (Repository.spec.pullRequests.feedback.allowedBots, ADR-0173).
	FeedbackBots []string
	// AutoRebase re-reviews a pull request item at its new head automatically before the verdict
	// (Repository.spec.pullRequests.review.autoRebase, ADR-0211); AutoRebaseSettle is the quiet period (0 = default).
	AutoRebase       bool
	AutoRebaseSettle time.Duration
	// NarrowsApprovalPolicies is set when the repository declares approvalPolicyRefs (even []); the gate's policies are
	// then narrowed to ApprovalPolicyRefs (ADR-0180), so [] allows none.
	NarrowsApprovalPolicies bool
	ApprovalPolicyRefs      []string
}

// ModuleScope is the module-scope policy as configured (defaults are applied by the scope package).
type ModuleScope struct {
	Type               string
	SharedPaths        []string
	NonBuildPaths      []string
	ExtraNonBuildPaths []string
}

// Resolver resolves a Repository definition by name. Implementations: K8sResolver (from the API server, the definition
// CRD), MemoryResolver (tests).
type Resolver interface {
	Resolve(ctx context.Context, name string) (Repository, error)
}
