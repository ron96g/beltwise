// Package decisions keeps an item's decided plan decisions (ADR-0149): the decision ledger is derived from the item's
// live, answered decision Clarifications — newest answer per decision id wins — and an answered decision is decided:
// it is never asked again, the planner records it under `resolved`, and publish refuses a plan that re-opens it.
// Pure: the caller lists the Clarifications.
package decisions

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
)

// Entry is one decided decision.
type Entry struct {
	ID            string    `json:"id"`
	Question      string    `json:"question"`
	Choice        string    `json:"choice"`
	Note          string    `json:"note,omitempty"`
	By            string    `json:"by,omitempty"`
	At            time.Time `json:"at"`
	Clarification string    `json:"clarification"`
}

// Ledger is the item's decided decisions by id.
type Ledger map[string]Entry

// Build derives the ledger of an item from its Clarifications: answered decision sheets that are not superseded.
func Build(item string, clarifications []factoryv1.Clarification) Ledger {
	cs := make([]factoryv1.Clarification, 0, len(clarifications))
	for _, c := range clarifications {
		if c.Spec.WorkItemRef.Name == item && !factoryv1.IsSuperseded(c.Labels) && len(c.Spec.DecisionAnswers) > 0 {
			cs = append(cs, c)
		}
	}
	sort.SliceStable(cs, func(i, j int) bool {
		a, b := cs[i], cs[j]
		if !a.CreationTimestamp.Equal(&b.CreationTimestamp) {
			return a.CreationTimestamp.Before(&b.CreationTimestamp)
		}
		return a.Name < b.Name
	})
	out := Ledger{}
	for _, c := range cs {
		questions := map[string]string{}
		for _, d := range c.Spec.Decisions {
			questions[d.ID] = d.Question
		}
		for _, a := range c.Spec.DecisionAnswers {
			out[a.DecisionID] = Entry{ID: a.DecisionID, Question: strings.TrimSpace(questions[a.DecisionID]), Choice: a.Choice,
				Note: strings.TrimSpace(a.Note), By: c.Spec.AnsweredBy, At: c.CreationTimestamp.Time, Clarification: c.Name}
		}
	}
	return out
}

// IDs are the ledger's decision ids, sorted.
func (l Ledger) IDs() []string {
	ids := make([]string, 0, len(l))
	for id := range l {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// Answer renders an entry's choice for a human or a model ("other: <note>" for a free-text answer).
func (e Entry) Answer() string {
	switch {
	case e.Choice == "other" || e.Choice == "":
		return "other: " + e.Note
	case e.Note != "":
		return e.Choice + " — " + e.Note
	}
	return e.Choice
}

// Render is the `decision-ledger` input a planning run reads (ADR-0149 §2).
func (l Ledger) Render() string {
	var b strings.Builder
	b.WriteString("# Decided decisions\n\n")
	b.WriteString("A human decided these. They are **decided**: never put them in `decisions` again and never re-ask them. ")
	b.WriteString("Record each one under `resolved` exactly as below — `id`, `question`, `choice` and `note` copied verbatim — ")
	b.WriteString("and say in `appliedIn` where the plan applies it. Do not paraphrase the human's choice into a rationale.\n")
	for _, id := range l.IDs() {
		e := l[id]
		fmt.Fprintf(&b, "\n## %s\n\n- question: %s\n- choice: %s\n", id, e.Question, e.Choice)
		if e.Note != "" {
			fmt.Fprintf(&b, "- note: %s\n", e.Note)
		}
		if e.By != "" {
			fmt.Fprintf(&b, "- decided by: %s\n", e.By)
		}
	}
	return b.String()
}

// Sheet reads a plan's open decisions (`decisions[]`).
func Sheet(content string) []factoryv1.DecisionQuestion {
	var doc struct {
		Decisions []factoryv1.DecisionQuestion `json:"decisions"`
	}
	if json.Unmarshal([]byte(content), &doc) != nil {
		return nil
	}
	return doc.Decisions
}

// Resolved is one entry of a plan's `resolved[]`.
type Resolved struct {
	ID        string `json:"id"`
	Question  string `json:"question"`
	Choice    string `json:"choice"`
	Note      string `json:"note,omitempty"`
	AppliedIn string `json:"appliedIn"`
}

func norm(s string) string { return strings.Join(strings.Fields(s), " ") }

// Validate checks a plan against the ledger (ADR-0149 §3): an open decision must not be decided already, a resolved
// entry must be a ledger entry with the same choice and note, and every decided decision is recorded as resolved.
func Validate(content string, l Ledger) []string {
	var doc struct {
		Decisions []factoryv1.DecisionQuestion `json:"decisions"`
		Resolved  []Resolved                   `json:"resolved"`
	}
	if err := json.Unmarshal([]byte(content), &doc); err != nil {
		return nil // the JSON Schema reports malformed content
	}
	var out []string
	for _, d := range doc.Decisions {
		if e, ok := l[d.ID]; ok {
			out = append(out, fmt.Sprintf("%s is already decided (%s); move it to `resolved` and do not ask it again", d.ID, e.Answer()))
		}
	}
	seen := map[string]bool{}
	for _, r := range doc.Resolved {
		e, ok := l[r.ID]
		switch {
		case !ok:
			out = append(out, fmt.Sprintf("resolved %s is not a human decision (decided: %s); only the decision ledger's entries are resolved",
				r.ID, strings.Join(l.IDs(), ", ")))
		case norm(r.Choice) != norm(e.Choice) || norm(r.Note) != norm(e.Note):
			out = append(out, fmt.Sprintf("resolved %s must record the human's choice verbatim: choice %q, note %q", r.ID, e.Choice, e.Note))
		}
		seen[r.ID] = true
	}
	for _, id := range l.IDs() {
		if !seen[id] {
			out = append(out, fmt.Sprintf("%s is decided (%s) but missing from `resolved`; record it with where the plan applies it", id, l[id].Answer()))
		}
	}
	return out
}
