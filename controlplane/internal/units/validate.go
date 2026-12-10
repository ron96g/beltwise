package units

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/ron96g/beltwise/controlplane/internal/repository"
)

// BuildAllowlist resolves the readiness-check allowlist of an item's repositories (ADR-0114 §3): the one builder the
// engine and publish_artifact share (ADR-0147), so a manifest valid at publish is valid at implement.
func BuildAllowlist(ctx context.Context, repos repository.Resolver, names []string) (Allowlist, error) {
	if repos == nil || len(names) == 0 {
		return Allowlist{}, nil
	}
	allowed := Allowlist{Repositories: make([]string, 0, len(names)), Checks: map[string][]string{}}
	for _, name := range names {
		repo, err := repos.Resolve(ctx, name)
		if err != nil {
			return Allowlist{}, fmt.Errorf("resolve repository %q: %w", name, err)
		}
		allowed.Repositories = append(allowed.Repositories, name)
		checks := make([]string, 0, len(repo.Checks))
		for c := range repo.Checks {
			checks = append(checks, c)
		}
		sort.Strings(checks) // a stable "declares:" list
		allowed.Checks[name] = checks
	}
	return allowed, nil
}

// Declared is the allowlist as `repository → [repository/check]`, for a repair error.
func (a Allowlist) Declared() map[string][]string {
	out := make(map[string][]string, len(a.Repositories))
	for _, r := range a.Repositories {
		ids := []string{}
		for _, c := range a.Checks[r] {
			ids = append(ids, r+"/"+c)
		}
		out[r] = ids
	}
	return out
}

// ValidationPlan is the part of a `validation-plan` the factory checks beyond its JSON Schema (ADR-0150): the named
// checks it maps and its manual reviews and who references them.
type ValidationPlan struct {
	// Checks are every `repository/check` identity the plan names (criteria, checks, preflight, units).
	Checks []string
	// ManualReviews are the ids of its `manualReview` entries.
	ManualReviews []string
	// CriterionReviews maps a criterion id to the manual review ids it relies on.
	CriterionReviews map[string][]string
	// ReviewCriteria maps a manual review id to the criterion ids it covers.
	ReviewCriteria map[string][]string
	// Criteria are the plan's criterion ids.
	Criteria []string
}

// ParseValidationPlan reads the canonical validation plan (the ArtifactType's schema, ADR-0150). Only that shape is
// read: a drifted shape is refused by the schema at publish, where the planner repairs it.
func ParseValidationPlan(content string) (ValidationPlan, error) {
	var raw struct {
		Criteria []struct {
			ID            string   `json:"id"`
			Checks        []string `json:"checks"`
			ManualReviews []string `json:"manualReviews"`
		} `json:"criteria"`
		Checks    []string `json:"checks"`
		Preflight []string `json:"preflight"`
		Units     []struct {
			Obligations []struct {
				Checks []string `json:"checks"`
			} `json:"obligations"`
		} `json:"units"`
		ManualReview []struct {
			ID       string   `json:"id"`
			Criteria []string `json:"criteria"`
		} `json:"manualReview"`
	}
	if err := json.Unmarshal([]byte(content), &raw); err != nil {
		return ValidationPlan{}, fmt.Errorf("the validation plan is not the canonical shape: %w", err)
	}
	vp := ValidationPlan{CriterionReviews: map[string][]string{}, ReviewCriteria: map[string][]string{}}
	seen := map[string]bool{}
	add := func(id string) {
		if id != "" && !seen[id] {
			seen[id] = true
			vp.Checks = append(vp.Checks, id)
		}
	}
	for _, c := range raw.Criteria {
		vp.Criteria = append(vp.Criteria, c.ID)
		vp.CriterionReviews[c.ID] = c.ManualReviews
		for _, id := range c.Checks {
			add(id)
		}
	}
	for _, id := range raw.Checks {
		add(id)
	}
	for _, id := range raw.Preflight {
		add(id)
	}
	for _, u := range raw.Units {
		for _, o := range u.Obligations {
			for _, id := range o.Checks {
				add(id)
			}
		}
	}
	for _, m := range raw.ManualReview {
		vp.ManualReviews = append(vp.ManualReviews, m.ID)
		vp.ReviewCriteria[m.ID] = m.Criteria
	}
	return vp, nil
}

// CheckReferences returns a violation for every dangling reference inside a validation plan: a criterion's
// manualReviews must name manualReview ids, and a manual review's criteria must name the plan's criteria.
func CheckReferences(vp ValidationPlan) []string {
	reviews := map[string]bool{}
	for _, id := range vp.ManualReviews {
		reviews[id] = true
	}
	criteria := map[string]bool{}
	for _, id := range vp.Criteria {
		criteria[id] = true
	}
	var out []string
	for _, c := range vp.Criteria {
		for _, r := range vp.CriterionReviews[c] {
			if !reviews[r] {
				out = append(out, fmt.Sprintf("criterion %q names manual review %q, which `manualReview` does not declare (declares: %s)", c, r, declaredOrNone(vp.ManualReviews)))
			}
		}
	}
	for _, r := range vp.ManualReviews {
		for _, c := range vp.ReviewCriteria[r] {
			if !criteria[c] {
				out = append(out, fmt.Sprintf("manual review %q covers criterion %q, which `criteria` does not list", r, c))
			}
		}
	}
	return out
}

// CheckValidationPlan returns a violation for every check the plan names that the item's repositories do not declare
// (a human verification is a manualReview entry, never a check).
func CheckValidationPlan(vp ValidationPlan, allowed Allowlist) []string {
	if !allowed.Enabled() {
		return nil
	}
	var out []string
	for _, id := range vp.Checks {
		if err := allowed.check("-", "-", id); err != nil {
			out = append(out, strings.Replace(strings.Replace(err.Error(), `unit "-": obligation "-" names`, "the plan names", 1),
				`unit "-": obligation "-" has`, "the plan has", 1))
		}
	}
	return out
}

// CheckManualReviews returns a violation for every manual obligation whose `review` is not one of the validation plan's
// manual reviews (ADR-0147: a manual obligation corresponds to a manualReview entry). An obligation without a review id
// is refused.
func CheckManualReviews(m Manifest, vp ValidationPlan) []string {
	known := map[string]bool{}
	for _, id := range vp.ManualReviews {
		known[id] = true
	}
	var out []string
	for _, u := range m.Units {
		for _, o := range ManualObligations(u) {
			switch {
			case o.Manual.Review == "":
				out = append(out, fmt.Sprintf("unit %q: manual obligation %q must name its validation plan manualReview entry in manual.review (one of: %s)",
					u.ID, o.ID, declaredOrNone(vp.ManualReviews)))
			case o.Manual.Review != "" && !known[o.Manual.Review]:
				out = append(out, fmt.Sprintf("unit %q: manual obligation %q names manualReview %q, which the validation plan does not declare (declares: %s)",
					u.ID, o.ID, o.Manual.Review, declaredOrNone(vp.ManualReviews)))
			}
		}
	}
	return out
}
