package approvalpolicy

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/ron96g/beltwise/controlplane/internal/decisions"
	"github.com/ron96g/beltwise/controlplane/internal/scope"
	"github.com/ron96g/beltwise/controlplane/internal/units"
)

// Authority is what a signal's pass may establish (ADR-0180 §2).
type Authority int

const (
	// RestrictiveOnly signals read what an agent produced (a schema-typed field): they can only make a policy
	// stricter, so a policy made only of them never approves.
	RestrictiveOnly Authority = iota
	// ControlPlane signals are computed by the control plane itself (paths, sizes, check results): a policy approves
	// only when at least one of them passed.
	ControlPlane
)

type registered struct {
	signal    Signal
	authority Authority
}

// Registry maps a signal name to its implementation and authority (rule 4).
type Registry struct{ byName map[string]registered }

// NewRegistry returns an empty registry.
func NewRegistry() *Registry { return &Registry{byName: map[string]registered{}} }

// Register adds (or replaces) a signal with its authority.
func (r *Registry) Register(name string, s Signal, a Authority) { r.byName[name] = registered{s, a} }

// Get returns a signal by name.
func (r *Registry) Get(name string) (Signal, bool) { s, ok := r.byName[name]; return s.signal, ok }

// Authority returns a registered signal's authority (RestrictiveOnly when unknown).
func (r *Registry) Authority(name string) Authority { return r.byName[name].authority }

// Names lists the registered signals, sorted.
func (r *Registry) Names() []string {
	out := make([]string, 0, len(r.byName))
	for n := range r.byName {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// DefaultRegistry registers the built-in signals of ADR-0180 §2.
func DefaultRegistry() *Registry {
	r := NewRegistry()
	r.Register("changed-paths", SignalFunc(changedPaths), ControlPlane)
	r.Register("diff-size", SignalFunc(diffSize), ControlPlane)
	r.Register("checks", SignalFunc(checks), ControlPlane)
	r.Register("review-verdict", SignalFunc(reviewVerdict), RestrictiveOnly)
	r.Register("verification-outcome", SignalFunc(verificationOutcome), RestrictiveOnly)
	r.Register("open-decisions", SignalFunc(openDecisions), RestrictiveOnly)
	r.Register("manual-obligations", SignalFunc(manualObligations), RestrictiveOnly)
	r.Register("unit-count", SignalFunc(unitCount), RestrictiveOnly)
	return r
}

// SignalFunc adapts a function to Signal.
type SignalFunc func(ctx context.Context, rule Rule, facts Facts) SignalResult

// Evaluate implements Signal.
func (f SignalFunc) Evaluate(ctx context.Context, rule Rule, facts Facts) SignalResult {
	return f(ctx, rule, facts)
}

func pass(rule Rule, reason string) SignalResult {
	return SignalResult{Name: rule.Signal, Result: Pass, Reason: reason}
}
func fail(rule Rule, format string, a ...any) SignalResult {
	return SignalResult{Name: rule.Signal, Result: Fail, Reason: fmt.Sprintf(format, a...)}
}
func unknown(rule Rule, format string, a ...any) SignalResult {
	return SignalResult{Name: rule.Signal, Result: Unknown, Reason: fmt.Sprintf(format, a...)}
}

func changedPaths(ctx context.Context, rule Rule, f Facts) SignalResult {
	if len(rule.Allow) == 0 && len(rule.Deny) == 0 {
		return unknown(rule, "the rule names no allow or deny globs")
	}
	c, err := f.Change(ctx)
	if err != nil {
		return unknown(rule, "the change is unknown: %v", err)
	}
	if c.Truncated {
		return unknown(rule, "the change lists more paths than are recorded")
	}
	// Deny wins over allow: one denied path sends the gate to a human.
	for _, p := range c.Paths {
		for _, g := range rule.Deny {
			if scope.MatchAny([]string{g}, p) {
				return fail(rule, "%s matches deny %s", p, g)
			}
		}
	}
	if len(rule.Allow) > 0 {
		for _, p := range c.Paths {
			if !scope.MatchAny(rule.Allow, p) {
				return fail(rule, "%s matches no allow glob", p)
			}
		}
	}
	return pass(rule, fmt.Sprintf("%d changed paths allowed", len(c.Paths)))
}

func diffSize(ctx context.Context, rule Rule, f Facts) SignalResult {
	if rule.MaxLinesChanged == nil && rule.MaxFiles == nil {
		return unknown(rule, "the rule sets no maxLinesChanged or maxFiles")
	}
	c, err := f.Change(ctx)
	if err != nil {
		return unknown(rule, "the change is unknown: %v", err)
	}
	if rule.MaxLinesChanged != nil && c.Lines > *rule.MaxLinesChanged {
		return fail(rule, "%d lines changed > %d", c.Lines, *rule.MaxLinesChanged)
	}
	if rule.MaxFiles != nil && c.Files > *rule.MaxFiles {
		return fail(rule, "%d files changed > %d", c.Files, *rule.MaxFiles)
	}
	return pass(rule, fmt.Sprintf("%d files, %d lines", c.Files, c.Lines))
}

func checks(ctx context.Context, rule Rule, f Facts) SignalResult {
	if rule.Require != "" && rule.Require != "passed" {
		return unknown(rule, "require %q is not supported", rule.Require)
	}
	cs, err := f.Checks(ctx)
	if err != nil {
		return unknown(rule, "the checks are unknown: %v", err)
	}
	if len(cs) == 0 {
		if !f.HasCandidate() {
			return unknown(rule, "there is no candidate commit to check")
		}
		declared, err := f.ChecksDeclared(ctx)
		if err != nil || !declared {
			return unknown(rule, "no check ran at the candidate and none is declared")
		}
		r := unknown(rule, "waiting for the declared checks to run at the candidate")
		r.Pending = true
		return r
	}
	for _, c := range cs {
		if c.Finished && c.Result != "pass" {
			return fail(rule, "check %s did not pass (%s)", c.Name, c.Result)
		}
	}
	for _, c := range cs {
		if !c.Finished {
			r := unknown(rule, "check %s is still running", c.Name)
			r.Pending = true
			return r
		}
	}
	return pass(rule, fmt.Sprintf("%d checks passed", len(cs)))
}

// reviewVerdict reads the schema-typed `verdict` of the newest review report; only the allow list can pass it.
func reviewVerdict(ctx context.Context, rule Rule, f Facts) SignalResult {
	if len(rule.Allow) == 0 {
		return unknown(rule, "the rule allows no verdict")
	}
	content, ok, err := f.ArtifactAt(ctx, "code-review-report", "pr-review-report")
	if err != nil || !ok {
		return unknown(rule, "no review report of the candidate commit")
	}
	var doc struct {
		Verdict string `json:"verdict"`
	}
	if json.Unmarshal([]byte(content), &doc) != nil || doc.Verdict == "" {
		return unknown(rule, "the review report has no verdict")
	}
	for _, a := range rule.Allow {
		if a == doc.Verdict {
			return pass(rule, "verdict "+doc.Verdict)
		}
	}
	return fail(rule, "verdict %s is not allowed", doc.Verdict)
}

func verificationOutcome(ctx context.Context, rule Rule, f Facts) SignalResult {
	content, ok, err := f.ArtifactAt(ctx, "verification-report")
	if err != nil || !ok {
		return unknown(rule, "no verification report of the candidate commit")
	}
	var doc struct {
		Outcome  string `json:"outcome"`
		Criteria []struct {
			ID     string `json:"id"`
			Status string `json:"status"`
		} `json:"criteria"`
	}
	if json.Unmarshal([]byte(content), &doc) != nil || doc.Outcome == "" {
		return unknown(rule, "the verification report has no outcome")
	}
	if doc.Outcome != "pass" {
		return fail(rule, "verification outcome %s", doc.Outcome)
	}
	for _, c := range doc.Criteria {
		if c.Status == "manual-review-pending" {
			return fail(rule, "criterion %s awaits a manual review", c.ID)
		}
	}
	return pass(rule, "verification outcome pass")
}

func openDecisions(ctx context.Context, rule Rule, f Facts) SignalResult {
	content, ok, err := f.Artifact(ctx, "implementation-plan")
	if err != nil || !ok {
		return unknown(rule, "no implementation plan")
	}
	ledger, err := f.Ledger(ctx)
	if err != nil {
		return unknown(rule, "the decision ledger is unknown: %v", err)
	}
	var open []string
	for _, d := range decisions.Sheet(content) {
		if _, decided := ledger[d.ID]; d.Required && !decided {
			open = append(open, d.ID)
		}
	}
	if len(open) > 0 {
		return fail(rule, "open required decisions: %s", strings.Join(open, ", "))
	}
	return pass(rule, "no open required decision")
}

func manifest(ctx context.Context, f Facts) (units.Manifest, error) {
	content, ok, err := f.Artifact(ctx, "units-of-work")
	if err != nil {
		return units.Manifest{}, err
	}
	if !ok {
		return units.Manifest{}, fmt.Errorf("no units-of-work manifest")
	}
	return units.ParseUnitManifest(content, nil, units.Allowlist{})
}

func manualObligations(ctx context.Context, rule Rule, f Facts) SignalResult {
	m, err := manifest(ctx, f)
	if err != nil {
		return unknown(rule, "%v", err)
	}
	for _, u := range m.Units {
		if len(units.ManualObligations(u)) > 0 {
			return fail(rule, "unit %s has a manual obligation", u.ID)
		}
	}
	return pass(rule, "no manual obligation")
}

func unitCount(ctx context.Context, rule Rule, f Facts) SignalResult {
	if rule.MaxUnits == nil {
		return unknown(rule, "the rule sets no maxUnits")
	}
	m, err := manifest(ctx, f)
	if err != nil {
		return unknown(rule, "%v", err)
	}
	if len(m.Units) > *rule.MaxUnits {
		return fail(rule, "%d units > %d", len(m.Units), *rule.MaxUnits)
	}
	return pass(rule, fmt.Sprintf("%d units", len(m.Units)))
}

// NamesWith lists the registered signals of one authority, sorted.
func (r *Registry) NamesWith(a Authority) []string {
	var out []string
	for _, n := range r.Names() {
		if r.byName[n].authority == a {
			out = append(out, n)
		}
	}
	return out
}
