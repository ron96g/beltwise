package modelselect

import (
	"fmt"
	"slices"
	"strings"
)

// FirstFit is the default selector (ADR-0181 §2, ADR-0188 §1): the first candidate, in pool order, of the first
// family not avoided — or, with a spread, of the Slot-th remaining family round-robin. When every family is avoided it
// falls back to the full pool and reports Unmet; a missing second family never blocks.
type FirstFit struct{}

// Families lists the pool's distinct families in pool order.
func Families(pool []Candidate) []string {
	var out []string
	for _, c := range pool {
		if !slices.Contains(out, c.Family) {
			out = append(out, c.Family)
		}
	}
	return out
}

// Expansion is the family set an each-family fan-out runs every branch on (ADR-0207).
type Expansion struct {
	Families  []string
	Diversity Diversity
	Reason    string
}

// EachFamily expands a fan-out over the pool's families left after avoid, in pool order (ADR-0207). Every family
// avoided falls back to the full pool; fewer than two families is Unmet (each branch then runs once). Pure.
func EachFamily(pool []Candidate, avoid []string) Expansion {
	all := Families(pool)
	var left []string
	for _, f := range all {
		if !slices.Contains(avoid, f) {
			left = append(left, f)
		}
	}
	switch {
	case len(all) == 0:
		return Expansion{Diversity: Unmet, Reason: "no model pool; every branch runs once"}
	case len(left) == 0:
		return Expansion{Families: all, Diversity: Unmet, Reason: fmt.Sprintf("every configured family (%s) is avoided (%s); fell back to the full pool", strings.Join(all, ", "), strings.Join(avoid, ", "))}
	case len(left) == 1:
		return Expansion{Families: left, Diversity: Unmet, Reason: fmt.Sprintf("only one family (%s) is usable; every branch runs once", left[0])}
	}
	e := Expansion{Families: left, Diversity: Met, Reason: "each branch on " + strings.Join(left, ", ")}
	if len(avoid) > 0 {
		e.Reason += "; avoids " + strings.Join(avoid, ", ")
	}
	return e
}

// Select implements Selector. pool must be non-empty.
func (FirstFit) Select(pool []Candidate, c Constraint) Choice {
	if c.Family != "" {
		return pinned(pool, c)
	}
	all := Families(pool)
	var left []string
	for _, f := range all {
		if !slices.Contains(c.Avoid, f) {
			left = append(left, f)
		}
	}
	diversity, reason := Unconstrained, ""
	switch {
	case len(c.Avoid) > 0 && len(left) == 0:
		left = all
		diversity = Unmet
		reason = fmt.Sprintf("every configured family (%s) is avoided (%s); fell back to the full pool", strings.Join(all, ", "), strings.Join(c.Avoid, ", "))
	case len(c.Avoid) > 0:
		diversity = Met
		reason = "avoids " + strings.Join(c.Avoid, ", ")
	}
	family := left[0]
	if c.Spread {
		family = left[c.Slot%len(left)]
		switch {
		case diversity == Unmet:
		case len(all) < 2:
			diversity, reason = Unmet, fmt.Sprintf("only one family (%s) is configured; the spread cannot vary it", all[0])
		case diversity == Unconstrained:
			diversity, reason = Met, fmt.Sprintf("spread over %s", strings.Join(left, ", "))
		}
	}
	for _, cand := range pool {
		if cand.Family == family {
			return Choice{Candidate: cand, Diversity: diversity, Reason: reason}
		}
	}
	return Choice{Candidate: pool[0], Diversity: diversity, Reason: reason}
}

// pinned chooses the first candidate of the pinned family; met only when the recorded set has two families none of which
// is avoided. A family gone from the pool since the expansion falls back to the first candidate, unmet.
func pinned(pool []Candidate, c Constraint) Choice {
	for _, cand := range pool {
		if cand.Family != c.Family {
			continue
		}
		switch {
		case len(c.Families) < 2:
			return Choice{Candidate: cand, Diversity: Unmet, Reason: fmt.Sprintf("only one family (%s) is usable; the branch runs once", c.Family)}
		case slices.ContainsFunc(c.Families, func(f string) bool { return slices.Contains(c.Avoid, f) }):
			return Choice{Candidate: cand, Diversity: Unmet, Reason: fmt.Sprintf("every configured family is avoided (%s); fell back to the full pool", strings.Join(c.Avoid, ", "))}
		}
		return Choice{Candidate: cand, Diversity: Met, Reason: fmt.Sprintf("each-family: %s of %s", c.Family, strings.Join(c.Families, ", "))}
	}
	return Choice{Candidate: pool[0], Diversity: Unmet, Reason: fmt.Sprintf("family %s is no longer in the pool; fell back to %s", c.Family, pool[0].Family)}
}
