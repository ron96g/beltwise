// Package units parses and reasons about the approved `units-of-work` manifest (ADR-0114).
//
// A Unit is a derived concept: it is a slice of the manifest artifact, and its progress is computed from the item's
// runs, artifacts and checks. There is no `Unit` CRD and no stored per-Unit status — a second mutable copy drifts from
// the resources (ADR-0114 §1, v1's ADR-0047 lesson). This package is pure: it validates the manifest and selects the
// next Unit whose dependencies are ready, with no dependency on Kubernetes.
package units

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// idPattern is the stable identifier shape a Unit or obligation id must match (mirrors the ArtifactType's JSON Schema).
var idPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`)

// Obligation is one completion obligation of a Unit: what the attempt must satisfy, proven either by named readiness
// checks or verified by a human at code review and in the pull request (a manual obligation, ADR-0147, ADR-0153).
type Obligation struct {
	ID          string `json:"id"`
	Description string `json:"description"`
	// Checks are the `repository/check` readiness identities that must pass for this obligation.
	Checks []string `json:"checks,omitempty"`
	// Manual makes the obligation human-verified: a per-Unit review confirms it after the Unit's checks pass.
	Manual *Manual `json:"manual,omitempty"`
}

// Manual is a human-verified obligation (verified at code review and in the PR, never by a stop per Unit; ADR-0153):
// what the reviewer must look at, and the validation plan's manualReview entry it corresponds to.
type Manual struct {
	ReviewFocus string `json:"reviewFocus"`
	// Review is the id of the validation plan's manualReview entry (cross-referenced at publish).
	Review string `json:"review,omitempty"`
}

// Unit is one independently deliverable slice of the plan's manifest.
type Unit struct {
	ID        string   `json:"id"`
	Title     string   `json:"title"`
	DependsOn []string `json:"dependsOn"`
	// Criteria are the acceptance-criterion ids this Unit delivers.
	Criteria    []string     `json:"criteria"`
	Obligations []Obligation `json:"obligations"`
}

// Manifest is the decoded `units-of-work` artifact.
type Manifest struct {
	Units []Unit `json:"units"`
}

// Allowlist is the set of readiness-check identities a manifest's obligations may name (ADR-0114 §3): the item's
// repositories and the checks each declares. The engine builds it from the item's Repository resources and passes it to
// ParseUnitManifest, so a manifest that invents a repository or a check is rejected early — with the allowed names —
// instead of a Unit failing later when its readiness CheckRun cannot resolve (ADR-0114 §3). The zero value disables the
// rule (an item with no repositories has nothing to enforce), so the parser stays pure and usable on its own.
type Allowlist struct {
	// Repositories are the item's Repository CR names, in order, so a rejection can name them.
	Repositories []string
	// Checks maps each repository name to the check names it declares.
	Checks map[string][]string
}

// Enabled reports whether the allowlist constrains a manifest.
func (a Allowlist) Enabled() bool { return len(a.Repositories) > 0 }

// check reports whether a `repository/check` identity is one the allowlist permits, or why not.
func (a Allowlist) check(unit, obligation, identity string) error {
	repo, name, ok := SplitCheck(identity)
	if !ok {
		return fmt.Errorf("unit %q: obligation %q has an invalid readiness check %q (want <repository>/<check>)",
			unit, obligation, identity)
	}
	if !contains(a.Repositories, repo) {
		return fmt.Errorf("unit %q: obligation %q names readiness check %q, but repository %q is not one of the item's repositories (%s)",
			unit, obligation, identity, repo, strings.Join(a.Repositories, ", "))
	}
	if !contains(a.Checks[repo], name) {
		return fmt.Errorf("unit %q: obligation %q names readiness check %q, but repository %q declares no check %q (declares: %s)",
			unit, obligation, identity, repo, name, declaredOrNone(a.Checks[repo]))
	}
	return nil
}

// declaredOrNone renders a repository's declared check names for an error message.
func declaredOrNone(checks []string) string {
	if len(checks) == 0 {
		return "none"
	}
	return strings.Join(checks, ", ")
}

// SplitCheck splits a `repository/check` readiness identity into its parts, or reports it malformed (an empty part or
// an extra slash). It is the one definition of the identity's shape, shared by the parser, the engine and the UI API
// (rule 20).
func SplitCheck(check string) (repository, name string, ok bool) {
	repo, name, found := strings.Cut(check, "/")
	if !found || repo == "" || name == "" || strings.Contains(name, "/") {
		return "", "", false
	}
	return repo, name, true
}

// contains reports whether list holds s.
func contains(list []string, s string) bool {
	for _, item := range list {
		if item == s {
			return true
		}
	}
	return false
}

// ParseUnitManifest decodes and validates a `units-of-work` manifest. It rejects the deterministic gaps — a malformed
// document, duplicate or unstable ids, a missing title, an empty obligation or check list, an unknown/self dependency,
// a dependency cycle, an acceptance criterion no Unit delivers, and a readiness check the item's repositories do not
// permit — with a clear error, so the engine never infers a plan. `requiredCriteria` is the set of acceptance criteria
// the plan must deliver (empty when none is known). `allowed` is the item's readiness-check allowlist; its zero value
// disables that rule (the caller knows no repositories).
func ParseUnitManifest(content string, requiredCriteria []string, allowed Allowlist) (Manifest, error) {
	var m Manifest
	if err := json.Unmarshal([]byte(content), &m); err != nil {
		return Manifest{}, fmt.Errorf("the units-of-work manifest is not valid JSON: %w", err)
	}
	if len(m.Units) == 0 {
		return Manifest{}, fmt.Errorf("the units-of-work manifest has no units")
	}

	byID := make(map[string]bool, len(m.Units))
	for i := range m.Units {
		u := &m.Units[i]
		if !idPattern.MatchString(u.ID) {
			return Manifest{}, fmt.Errorf("unit id %q must be a short stable identifier", u.ID)
		}
		if byID[u.ID] {
			return Manifest{}, fmt.Errorf("duplicate unit id %q", u.ID)
		}
		byID[u.ID] = true
		if strings.TrimSpace(u.Title) == "" {
			return Manifest{}, fmt.Errorf("unit %q needs a title", u.ID)
		}
		if len(u.Obligations) == 0 {
			return Manifest{}, fmt.Errorf("unit %q needs at least one obligation", u.ID)
		}
		// Obligation ids are unique within their Unit (ADR-0139 §2): two Units may each have an `O1`, and a criterion may
		// be delivered by several Units; an obligation is identified by (unit, obligation).
		obligationIDs := make(map[string]bool, len(u.Obligations))
		for _, o := range u.Obligations {
			if !idPattern.MatchString(o.ID) {
				return Manifest{}, fmt.Errorf("unit %q: obligation id %q must be a short stable identifier", u.ID, o.ID)
			}
			if obligationIDs[o.ID] {
				return Manifest{}, fmt.Errorf("unit %q: duplicate obligation id %q", u.ID, o.ID)
			}
			obligationIDs[o.ID] = true
			if strings.TrimSpace(o.Description) == "" {
				return Manifest{}, fmt.Errorf("unit %q: obligation %q needs a description", u.ID, o.ID)
			}
			if o.Manual != nil {
				if len(o.Checks) > 0 {
					return Manifest{}, fmt.Errorf("unit %q: obligation %q is manual and names readiness checks; use one or the other", u.ID, o.ID)
				}
				if strings.TrimSpace(o.Manual.ReviewFocus) == "" {
					return Manifest{}, fmt.Errorf("unit %q: manual obligation %q needs a reviewFocus (what a human must look at)", u.ID, o.ID)
				}
				continue
			}
			if len(o.Checks) == 0 {
				return Manifest{}, fmt.Errorf("unit %q: obligation %q needs at least one readiness check, or manual: {reviewFocus} when a human verifies it", u.ID, o.ID)
			}
			for _, c := range o.Checks {
				if strings.TrimSpace(c) == "" {
					return Manifest{}, fmt.Errorf("unit %q: obligation %q has an empty readiness check", u.ID, o.ID)
				}
				if allowed.Enabled() {
					if err := allowed.check(u.ID, o.ID, c); err != nil {
						return Manifest{}, err
					}
				}
			}
		}
	}

	// Dependencies must name a known sibling and never the Unit itself.
	for _, u := range m.Units {
		for _, dep := range u.DependsOn {
			if dep == u.ID || !byID[dep] {
				return Manifest{}, fmt.Errorf("unit %q has an unknown or self dependency %q", u.ID, dep)
			}
		}
	}
	if cycle := findCycle(m.Units); cycle != nil {
		return Manifest{}, fmt.Errorf("unit dependency cycle: %s", strings.Join(cycle, " -> "))
	}

	delivered := make(map[string]bool)
	for _, u := range m.Units {
		for _, c := range u.Criteria {
			delivered[c] = true
		}
	}
	for _, c := range requiredCriteria {
		if !delivered[c] {
			return Manifest{}, fmt.Errorf("acceptance criterion %q is not delivered by any unit", c)
		}
	}
	return m, nil
}

// NextUnit returns the first Unit in manifest order that is not ready and whose dependencies are all ready. For an
// acyclic manifest with at least one incomplete Unit this always finds one, so the engine can implement one Unit at a
// time (ADR-0114 §2).
func (m Manifest) NextUnit(ready map[string]bool) (Unit, bool) {
	for _, u := range m.Units {
		if ready[u.ID] {
			continue
		}
		if m.dependenciesReady(u, ready) {
			return u, true
		}
	}
	return Unit{}, false
}

func (m Manifest) dependenciesReady(u Unit, ready map[string]bool) bool {
	for _, dep := range u.DependsOn {
		if !ready[dep] {
			return false
		}
	}
	return true
}

// Checks returns the unique readiness-check identities a Unit's obligations require, in first-seen order.
func Checks(u Unit) []string {
	seen := map[string]bool{}
	var out []string
	for _, o := range u.Obligations {
		for _, c := range o.Checks {
			if !seen[c] {
				seen[c] = true
				out = append(out, c)
			}
		}
	}
	return out
}

// ManualObligations returns a Unit's human-verified obligations, in order.
func ManualObligations(u Unit) []Obligation {
	var out []Obligation
	for _, o := range u.Obligations {
		if o.Manual != nil {
			out = append(out, o)
		}
	}
	return out
}

// Attempt is the derived facts about one Unit's latest attempt, so its readiness can be computed purely (ADR-0114 §3).
// Both the engine and the read-only UI API build it from the item's resources — there is no stored Unit status.
type Attempt struct {
	// Run is the attempt's AgentRun name.
	Run string
	// Succeeded reports whether the attempt's run succeeded.
	Succeeded bool
	// HasResult reports whether the attempt published a unit-result artifact.
	HasResult bool
	// ResultUnit and ResultOutcome are the unit-result's fields (the Unit it names and its outcome).
	ResultUnit    string
	ResultOutcome string
	// CheckOutcomes maps a readiness-check identity ("repository/check") to its outcome: "pass", "fail" or "" (pending).
	CheckOutcomes map[string]string
}

// Progress is one Unit's derived readiness: whether it is ready, the attempt that decided it, and why it is not ready.
type Progress struct {
	Ready      bool
	Run        string
	Diagnostic string
}

// Ledger computes each Unit's readiness from its latest attempt (ADR-0114 §3): the attempt succeeded, published a
// schema-valid unit-result naming the Unit with outcome complete, and every readiness check its obligations require
// passed. A Unit with no attempt is `not started`. Pure — the caller supplies the attempts, so the engine and the UI
// API share one definition of readiness (rule 20).
func (m Manifest) Ledger(attempts map[string]Attempt) map[string]Progress {
	out := make(map[string]Progress, len(m.Units))
	for _, u := range m.Units {
		a, ok := attempts[u.ID]
		if !ok {
			out[u.ID] = Progress{Diagnostic: "not started"}
			continue
		}
		p := Progress{Run: a.Run}
		p.Ready, p.Diagnostic = attemptReady(u, a)
		out[u.ID] = p
	}
	return out
}

// attemptReady reports whether a Unit's attempt makes the Unit ready, and why not (ADR-0114 §3).
func attemptReady(u Unit, a Attempt) (bool, string) {
	if !a.Succeeded {
		return false, fmt.Sprintf("attempt %s did not succeed", a.Run)
	}
	if !a.HasResult {
		return false, fmt.Sprintf("no unit-result published by %s", a.Run)
	}
	if a.ResultUnit != u.ID {
		return false, fmt.Sprintf("the unit-result names unit %q, not %q", a.ResultUnit, u.ID)
	}
	if a.ResultOutcome != "complete" {
		return false, fmt.Sprintf("the unit-result outcome is %q", a.ResultOutcome)
	}
	for _, check := range Checks(u) {
		switch a.CheckOutcomes[check] {
		case "pass":
		case "fail":
			return false, fmt.Sprintf("readiness check %s failed", check)
		case "":
			return false, fmt.Sprintf("readiness check %s has not run", check)
		default:
			return false, fmt.Sprintf("readiness check %s is %s", check, a.CheckOutcomes[check])
		}
	}
	// Manual obligations do not gate a Unit (ADR-0153): they are verified at code review and in the pull request.
	return true, ""
}

// findCycle returns the ids of one dependency cycle, or nil when the graph is acyclic (DFS with a visiting set).
func findCycle(units []Unit) []string {
	const (
		visiting = 1
		done     = 2
	)
	byID := make(map[string]Unit, len(units))
	for _, u := range units {
		byID[u.ID] = u
	}
	state := map[string]int{}
	var walk func(id string, path []string) []string
	walk = func(id string, path []string) []string {
		switch state[id] {
		case done:
			return nil
		case visiting:
			return append(path, id)
		}
		state[id] = visiting
		for _, dep := range byID[id].DependsOn {
			if found := walk(dep, append(path, id)); found != nil {
				return found
			}
		}
		state[id] = done
		return nil
	}
	for _, u := range units {
		if found := walk(u.ID, nil); found != nil {
			return found
		}
	}
	return nil
}
