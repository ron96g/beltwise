// Package decide writes a human's decision on an Approval and answers on a Clarification (ADR-0135). It is the adapter
// behind the UI API's Decider and Answerer ports: it writes only the human-written spec fields, with optimistic
// concurrency (the resourceVersion read is the one written), and refuses an action on a gate that is no longer the
// item's open one. The engine — not this package — routes on the decision.
package decide

import (
	"context"
	"fmt"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/collab"
	"github.com/ron96g/beltwise/controlplane/internal/decisions"
	"github.com/ron96g/beltwise/controlplane/internal/ui"
)

// Gates writes decisions and answers.
type Gates struct {
	Client client.Client
	// Lock is the collaboration lock shared with ownership changes, so a gate decision and an ownership transfer
	// serialize (the check and the write are one critical section). Optional.
	Lock *collab.Mutex
}

// Decide records an approve/reject on an open, live Approval of the item's current gate.
func (g *Gates) Decide(ctx context.Context, namespace, name string, d ui.Decision) error {
	if g.Lock != nil {
		g.Lock.Lock()
		defer g.Lock.Unlock()
	}
	var a factoryv1.Approval
	if err := g.Client.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, &a); err != nil {
		if apierrors.IsNotFound(err) {
			return fmt.Errorf("approval %q: %w", name, ui.ErrNotFound)
		}
		return err
	}
	switch {
	case factoryv1.IsSuperseded(a.Labels):
		return fmt.Errorf("approval %q was superseded by a restart: %w", name, ui.ErrConflict)
	case a.Spec.Decision != "":
		return fmt.Errorf("approval %q is already decided (%s): %w", name, a.Spec.Decision, ui.ErrConflict)
	}
	if err := g.awaiting(ctx, namespace, a.Spec.WorkItemRef.Name, a.Spec.Stage, "AwaitingApproval"); err != nil {
		return fmt.Errorf("approval %q: %w", name, err)
	}
	for _, c := range d.CheckedCriteria {
		if !contains(a.Spec.Criteria, c) {
			return fmt.Errorf("criterion %q is not one of the gate's criteria: %w", c, ui.ErrInvalid)
		}
	}
	// Role-based gate approvers are enforced (ADR-0220 §1, ADR-0223): a collaborator whose mapped internal roles do
	// not include one of the gate's approver roles cannot decide, and ownership alone grants no gate authority.
	if d.EnforceApprovers && len(a.Spec.Approvers) > 0 {
		allowed := false
		for _, role := range a.Spec.Approvers {
			for _, r := range d.Roles {
				if strings.EqualFold(r, role) {
					allowed = true
				}
			}
		}
		if !allowed {
			return fmt.Errorf("your roles %v do not include an approver role of gate %q (%v): %w",
				d.Roles, a.Spec.Stage, a.Spec.Approvers, ui.ErrForbidden)
		}
	}
	a.Spec.Decision = d.Decision
	a.Spec.Comment = d.Reason
	a.Spec.DecidedBy = d.By
	a.Spec.CheckedCriteria = d.CheckedCriteria
	return conflictOrErr(g.Client.Update(ctx, &a))
}

// Answer records one non-empty answer per question on an open, live Clarification.
func (g *Gates) Answer(ctx context.Context, namespace, name string, answers []string, by string) error {
	var c factoryv1.Clarification
	if err := g.Client.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, &c); err != nil {
		if apierrors.IsNotFound(err) {
			return fmt.Errorf("clarification %q: %w", name, ui.ErrNotFound)
		}
		return err
	}
	switch {
	case factoryv1.IsSuperseded(c.Labels):
		return fmt.Errorf("clarification %q was superseded by a restart: %w", name, ui.ErrConflict)
	case len(c.Spec.Answers) > 0 || c.Status.Phase == "Answered":
		return fmt.Errorf("clarification %q is already answered: %w", name, ui.ErrConflict)
	case len(c.Spec.Decisions) > 0:
		return fmt.Errorf("clarification %q asks for decisions; answer each with {decisionId, choice, note}: %w", name, ui.ErrInvalid)
	case len(answers) != len(c.Spec.Questions):
		return fmt.Errorf("%d answer(s) for %d question(s): %w", len(answers), len(c.Spec.Questions), ui.ErrInvalid)
	}
	for i, a := range answers {
		if strings.TrimSpace(a) == "" {
			return fmt.Errorf("answer %d is empty: %w", i+1, ui.ErrInvalid)
		}
	}
	if err := g.awaiting(ctx, namespace, c.Spec.WorkItemRef.Name, c.Spec.Stage, "Blocked"); err != nil {
		return fmt.Errorf("clarification %q: %w", name, err)
	}
	c.Spec.Answers = answers
	c.Spec.AnsweredBy = by
	return conflictOrErr(g.Client.Update(ctx, &c))
}

// AnswerDecisions records a human's answers to a decision sheet (ADR-0139 §1): each answer names a known decision once,
// its choice is one of the decision's options or "other" with a note, and every required decision is answered. The
// plain Answers are filled one per question (an unanswered optional decision takes its recommendation) so the
// clarification reads as answered.
func (g *Gates) AnswerDecisions(ctx context.Context, namespace, name string, answers []ui.DecisionAnswer, by string) error {
	var c factoryv1.Clarification
	if err := g.Client.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, &c); err != nil {
		if apierrors.IsNotFound(err) {
			return fmt.Errorf("clarification %q: %w", name, ui.ErrNotFound)
		}
		return err
	}
	switch {
	case factoryv1.IsSuperseded(c.Labels):
		return fmt.Errorf("clarification %q was superseded by a restart: %w", name, ui.ErrConflict)
	case len(c.Spec.DecisionAnswers) > 0 || len(c.Spec.Answers) > 0 || c.Status.Phase == "Answered":
		return fmt.Errorf("clarification %q is already answered: %w", name, ui.ErrConflict)
	case len(c.Spec.Decisions) == 0:
		return fmt.Errorf("clarification %q has no decisions; answer its questions as strings: %w", name, ui.ErrInvalid)
	}
	byID := map[string]factoryv1.DecisionQuestion{}
	for _, d := range c.Spec.Decisions {
		byID[d.ID] = d
	}
	// A decision decided on an earlier sheet is decided (ADR-0149 §5): it need not be answered again here.
	var all factoryv1.ClarificationList
	if err := g.Client.List(ctx, &all, client.InNamespace(namespace)); err != nil {
		return err
	}
	ledger := decisions.Build(c.Spec.WorkItemRef.Name, all.Items)
	given := map[string]factoryv1.DecisionAnswer{}
	for _, a := range answers {
		d, ok := byID[a.DecisionID]
		switch {
		case !ok:
			return fmt.Errorf("unknown decision %q: %w", a.DecisionID, ui.ErrInvalid)
		case given[a.DecisionID].DecisionID != "":
			return fmt.Errorf("decision %q is answered twice: %w", a.DecisionID, ui.ErrInvalid)
		case a.Choice == "other" && strings.TrimSpace(a.Note) == "":
			return fmt.Errorf("decision %q: \"other\" needs a note: %w", a.DecisionID, ui.ErrInvalid)
		case a.Choice != "other" && !contains(d.Options, a.Choice):
			return fmt.Errorf("decision %q: %q is not one of its options: %w", a.DecisionID, a.Choice, ui.ErrInvalid)
		}
		given[a.DecisionID] = factoryv1.DecisionAnswer{DecisionID: a.DecisionID, Choice: a.Choice, Note: strings.TrimSpace(a.Note)}
	}
	plain := make([]string, 0, len(c.Spec.Decisions))
	recorded := make([]factoryv1.DecisionAnswer, 0, len(given))
	for _, d := range c.Spec.Decisions {
		a, ok := given[d.ID]
		if !ok {
			if e, decided := ledger[d.ID]; decided {
				plain = append(plain, "(decided earlier) "+e.Answer())
				continue
			}
			if d.Required {
				return fmt.Errorf("required decision %q is not answered: %w", d.ID, ui.ErrInvalid)
			}
			plain = append(plain, "(default) "+d.Recommendation)
			continue
		}
		recorded = append(recorded, a)
		text := a.Choice
		if a.Note != "" {
			text += " — " + a.Note
		}
		plain = append(plain, text)
	}
	if err := g.awaiting(ctx, namespace, c.Spec.WorkItemRef.Name, c.Spec.Stage, "Blocked"); err != nil {
		return fmt.Errorf("clarification %q: %w", name, err)
	}
	c.Spec.DecisionAnswers = recorded
	c.Spec.Answers = plain
	c.Spec.AnsweredBy = by
	return conflictOrErr(g.Client.Update(ctx, &c))
}

// awaiting checks the item still waits at this stage for a human: an action on a gate the item has moved past is a
// conflict, never applied to a different state than the human saw.
func (g *Gates) awaiting(ctx context.Context, namespace, item, stage, phase string) error {
	var wi factoryv1.WorkItem
	if err := g.Client.Get(ctx, client.ObjectKey{Namespace: namespace, Name: item}, &wi); err != nil {
		if apierrors.IsNotFound(err) {
			return fmt.Errorf("work item %q: %w", item, ui.ErrNotFound)
		}
		return err
	}
	if wi.Status.Stage != stage || string(wi.Status.Phase) != phase {
		return fmt.Errorf("the item is not waiting at stage %q (it is %s at %q): %w", stage, wi.Status.Phase, wi.Status.Stage, ui.ErrConflict)
	}
	return nil
}

func conflictOrErr(err error) error {
	if apierrors.IsConflict(err) {
		return fmt.Errorf("changed concurrently, reload and retry: %w", ui.ErrConflict)
	}
	return err
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}
