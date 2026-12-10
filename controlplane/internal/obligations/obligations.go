// Package obligations gathers an item's manual obligations (ADR-0153): the obligations a human verifies because no
// readiness check can. They never stop a Unit; they are assessed by the AI code review and listed as a reviewer
// checklist in the pull request. Pure: callers pass the artifacts' contents.
package obligations

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/decisions"
	"github.com/ron96g/beltwise/controlplane/internal/units"
)

// Criterion is an acceptance criterion a manual review covers.
type Criterion struct {
	ID          string `json:"id"`
	Description string `json:"description"`
}

// Item is one manual obligation with what a reviewer needs, and the AI code review's verdict when known.
type Item struct {
	Unit        string      `json:"unit"`
	Obligation  string      `json:"obligation"`
	Description string      `json:"description"`
	ReviewFocus string      `json:"reviewFocus"`
	Review      string      `json:"review,omitempty"`
	Focus       string      `json:"focus,omitempty"`
	Criteria    []Criterion `json:"criteria,omitempty"`
	Verdict     string      `json:"verdict,omitempty"`
	Evidence    []string    `json:"evidence,omitempty"`
}

// Key identifies an obligation (obligation ids are unique within their Unit).
func (i Item) Key() string { return i.Unit + "/" + i.Obligation }

// Collect returns the manual obligations of a units-of-work manifest, joined with the validation plan's manual reviews
// and the criteria they cover. Malformed content yields what can be read.
func Collect(unitsContent, validationPlan string) []Item {
	m, err := units.ParseUnitManifest(unitsContent, nil, units.Allowlist{})
	if err != nil {
		return nil
	}
	var vp struct {
		Criteria []struct {
			ID          string `json:"id"`
			Description string `json:"description"`
		} `json:"criteria"`
		ManualReview []struct {
			ID       string   `json:"id"`
			Focus    string   `json:"focus"`
			Criteria []string `json:"criteria"`
		} `json:"manualReview"`
	}
	_ = json.Unmarshal([]byte(validationPlan), &vp)
	criteria := map[string]string{}
	for _, c := range vp.Criteria {
		criteria[c.ID] = c.Description
	}
	var out []Item
	for _, u := range m.Units {
		for _, o := range units.ManualObligations(u) {
			it := Item{Unit: u.ID, Obligation: o.ID, Description: o.Description, ReviewFocus: o.Manual.ReviewFocus, Review: o.Manual.Review}
			for _, r := range vp.ManualReview {
				if r.ID == o.Manual.Review {
					it.Focus = r.Focus
					for _, c := range r.Criteria {
						it.Criteria = append(it.Criteria, Criterion{ID: c, Description: criteria[c]})
					}
				}
			}
			out = append(out, it)
		}
	}
	return out
}

// Assessment is one obligation verdict of a code-review-report (`obligations[]`).
type Assessment struct {
	Unit       string   `json:"unit"`
	Obligation string   `json:"obligation"`
	Verdict    string   `json:"verdict"`
	Evidence   []string `json:"evidence"`
	Note       string   `json:"note,omitempty"`
}

func assessments(reviewContent string) []Assessment {
	var doc struct {
		Obligations []Assessment `json:"obligations"`
	}
	_ = json.Unmarshal([]byte(reviewContent), &doc)
	return doc.Obligations
}

// WithVerdicts copies the code review's verdicts onto the items.
func WithVerdicts(items []Item, reviewContent string) []Item {
	byKey := map[string]Assessment{}
	for _, a := range assessments(reviewContent) {
		byKey[a.Unit+"/"+a.Obligation] = a
	}
	out := append([]Item(nil), items...)
	for i := range out {
		if a, ok := byKey[out[i].Key()]; ok {
			out[i].Verdict, out[i].Evidence = a.Verdict, a.Evidence
		}
	}
	return out
}

// Unassessed returns a violation for every manual obligation the code review does not assess, and for an assessment
// of an obligation that does not exist (ADR-0153).
func Unassessed(items []Item, reviewContent string) []string {
	known := map[string]bool{}
	for _, it := range items {
		known[it.Key()] = true
	}
	seen := map[string]bool{}
	var out []string
	for _, a := range assessments(reviewContent) {
		k := a.Unit + "/" + a.Obligation
		if !known[k] {
			out = append(out, fmt.Sprintf("obligation %s is not a manual obligation of this item", k))
		}
		seen[k] = true
	}
	for _, it := range items {
		if !seen[it.Key()] {
			out = append(out, fmt.Sprintf("manual obligation %s (%s) is not assessed: add it to `obligations` with verdict met, not-met or cannot-tell and the files that show it", it.Key(), it.ReviewFocus))
		}
	}
	return out
}

// RenderInput is the `review-obligations` input of the code-review run.
func RenderInput(items []Item) string {
	var b strings.Builder
	b.WriteString("# Manual obligations to assess\n\n")
	b.WriteString("No readiness check can prove these; a human verifies them in the pull request. Assess each in your ")
	b.WriteString("code-review-report's `obligations[]`: `{unit, obligation, verdict: met | not-met | cannot-tell, evidence: [file paths], note}`.\n")
	for _, it := range items {
		fmt.Fprintf(&b, "\n## %s\n\n- obligation: %s\n- review focus: %s\n", it.Key(), it.Description, it.ReviewFocus)
		if it.Focus != "" {
			fmt.Fprintf(&b, "- manual review %s: %s\n", it.Review, it.Focus)
		}
		for _, c := range it.Criteria {
			fmt.Fprintf(&b, "- criterion %s: %s\n", c.ID, c.Description)
		}
	}
	return b.String()
}

// Checklist is the pull request's reviewer checklist (ADR-0153): one unchecked task per manual obligation with its
// focus, the criteria, the human decisions and the AI review's verdict. Empty when there is nothing to verify.
func Checklist(items []Item, ledger decisions.Ledger) string {
	if len(items) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("## Reviewer checklist\n\nThe factory could not prove these with a check; please verify them in this pull request.\n\n")
	for _, it := range items {
		fmt.Fprintf(&b, "- [ ] **%s** — %s\n", it.Key(), it.ReviewFocus)
		for _, c := range it.Criteria {
			if c.Description != "" {
				fmt.Fprintf(&b, "  - %s: %s\n", c.ID, c.Description)
			}
		}
		if it.Verdict != "" {
			ev := ""
			if len(it.Evidence) > 0 {
				ev = " (" + strings.Join(it.Evidence, ", ") + ")"
			}
			fmt.Fprintf(&b, "  - AI code review: %s%s\n", it.Verdict, ev)
		}
	}
	if len(ledger) > 0 {
		b.WriteString("\n**Human decisions this change follows:**\n\n")
		ids := ledger.IDs()
		sort.Strings(ids)
		for _, id := range ids {
			e := ledger[id]
			fmt.Fprintf(&b, "- %s — %s: %s\n", id, e.Question, e.Answer())
		}
	}
	return b.String()
}

// Newest returns the newest live artifact content of a type for an item ("" when none).
func Newest(artifacts []factoryv1.Artifact, item, typ string) string {
	var newest *factoryv1.Artifact
	for i := range artifacts {
		a := &artifacts[i]
		if a.Spec.WorkItemRef.Name != item || a.Spec.ArtifactTypeRef.Name != typ || factoryv1.IsSuperseded(a.Labels) {
			continue
		}
		if newest == nil || a.CreationTimestamp.After(newest.CreationTimestamp.Time) ||
			(a.CreationTimestamp.Equal(&newest.CreationTimestamp) && a.Name > newest.Name) {
			newest = a
		}
	}
	if newest == nil {
		return ""
	}
	return newest.Spec.Content
}

// ForItem collects the item's manual obligations from its newest units-of-work and validation plan.
func ForItem(artifacts []factoryv1.Artifact, item string) []Item {
	return Collect(Newest(artifacts, item, "units-of-work"), Newest(artifacts, item, "validation-plan"))
}
