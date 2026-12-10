// Package approvalpolicy evaluates approval policies (ADR-0180): explicit, reviewable definitions that auto-approve a
// low-impact human-decided gate from the control plane's own deterministic signals. A signal returns pass, fail or
// unknown; unknown and errors count as fail (fail closed), and a policy never rejects — a gate it cannot approve goes
// to a human. No agent output approves anything: an artifact feeds a signal only through a schema-typed field the
// policy's allow list constrains.
package approvalpolicy

import (
	"context"

	"github.com/ron96g/beltwise/controlplane/internal/decisions"
)

// Modes.
const (
	ModeEnforce = "enforce"
	ModeDryRun  = "dry-run"
)

// Policy is a resolved ApprovalPolicy definition.
type Policy struct {
	Name       string
	Generation int64
	Mode       string
	Selector   Selector
	Rules      []Rule
}

// Selector restricts the gates a policy may apply to; an empty list matches any value.
type Selector struct {
	GateTypes, Workflows, Stages, Repositories []string
}

// Rule is one rule: a registered signal and its typed parameters.
type Rule struct {
	Signal                              string
	Allow, Deny                         []string
	MaxLinesChanged, MaxFiles, MaxUnits *int
	Require                             string
}

// Resolver resolves an ApprovalPolicy definition by name (from the API server; rule 22).
type Resolver interface {
	Resolve(ctx context.Context, namespace, name string) (Policy, error)
}

// Gate is the gate an Approval waits at, as recorded on the Approval when the engine created it.
type Gate struct {
	Namespace, Item, Workflow, Stage, GateType string
	Repositories                               []string
	// Commit is the candidate commit the gate's policies are evaluated against.
	Commit     string
	PolicyRefs []string
}

// Signal results.
const (
	Pass    = "pass"
	Fail    = "fail"
	Unknown = "unknown"
)

// SignalResult is one rule's result.
type SignalResult struct {
	Name, Result, Reason string
	// Pending marks an unknown that will resolve (a check still running): the gate is re-evaluated later.
	Pending bool
}

// Change is the gate's change from the pinned base to the candidate (`git diff --numstat`, ADR-0153).
type Change struct {
	Files, Lines int
	Paths        []string
	Truncated    bool
}

// Check is one newest-attempt check of the candidate.
type Check struct {
	Name, Result string
	// Finished is false while the check still runs.
	Finished bool
}

// Facts are the control plane's own records a signal reads. Every method may fail; a signal turns that into unknown.
type Facts interface {
	Change(ctx context.Context) (Change, error)
	Checks(ctx context.Context) ([]Check, error)
	// HasCandidate reports whether the gate has a candidate commit (none at a plan gate).
	HasCandidate() bool
	// ChecksDeclared reports whether the item's repositories declare checks (so a check may still come).
	ChecksDeclared(ctx context.Context) (bool, error)
	// Artifact returns the newest live artifact of one of the types (empty content, false when there is none).
	Artifact(ctx context.Context, types ...string) (string, bool, error)
	// ArtifactAt is Artifact restricted to artifacts produced by a run of the gate's candidate commit.
	ArtifactAt(ctx context.Context, types ...string) (string, bool, error)
	Ledger(ctx context.Context) (decisions.Ledger, error)
}

// FactsSource returns the facts of one gate.
type FactsSource interface {
	For(gate Gate) Facts
}

// Signal evaluates one rule against a gate's facts. Implementations are registered by name (rule 4).
type Signal interface {
	Evaluate(ctx context.Context, rule Rule, facts Facts) SignalResult
}

// Result is one policy's evaluation.
type Result struct {
	Name       string
	Generation int64
	Mode       string
	Passed     bool
	// Pending: no rule failed definitely, but one waits on a running check.
	Pending bool
	Reason  string
	Signals []SignalResult
}

// Decision is the evaluation of a gate's effective policies in name order: Winner is the first passing policy (nil when
// none passed). Approve is true only when the winner is enforcing.
type Decision struct {
	Results []Result
	Winner  *Result
	// Pending: a policy before (or instead of) the winner waits on a running check; decide later, once.
	Pending bool
}

// Approve reports whether the decision approves the gate.
func (d Decision) Approve() bool { return d.Winner != nil && d.Winner.Mode == ModeEnforce }

// Evaluator evaluates a gate's effective policies. The Approval controller depends on this port only.
type Evaluator interface {
	Evaluate(ctx context.Context, gate Gate) Decision
}
