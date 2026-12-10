// Package gate registers the workflow gate evaluators (AGENTS.md rule 4).
//
// The engine never switches on a gate's type string: it resolves the type through the registry and dispatches on the
// evaluator's Behaviour — a closed set of the engine's gate mechanisms (route on the outcome, create an Approval, run a
// check, advance at the unit barrier). Adding a gate type is registering an evaluator; the engine and the compiler are
// untouched. The concrete registry is wired in the composition root (rule 3); Default holds the built-in types.
package gate

import (
	"fmt"
	"sort"
	"sync"
)

// Behaviour is one of the engine's gate mechanisms. A gate type maps to exactly one behaviour; the engine dispatches
// on the behaviour, never on the type string.
type Behaviour string

const (
	// Automated routes the item on the stage's outcome: the next declared stage, or the end when none follows.
	Automated Behaviour = "automated"
	// Decision routes the item on the outcome its run reported, through the gate's routes.
	Decision Behaviour = "decision"
	// Approval creates a durable Approval and suspends the item; it resumes on the human's decision.
	Approval Behaviour = "approval"
	// Check runs the gate's named check against the item's candidate commit and routes on the result; a check gate with
	// no named check has nothing to run and advances like an automated gate.
	Check Behaviour = "check"
	// UnitBarrier advances the item when the unit stage's completeness barrier is met (the barrier itself is enforced by
	// the unit stage, ADR-0114 §4).
	UnitBarrier Behaviour = "unit-barrier"
	// Watch waits on an external state through the watcher registered for the gate type and routes on the outcome the
	// watcher observes (ADR-0161); until it observes one, the item waits and is re-checked periodically.
	Watch Behaviour = "watch"
)

// The built-in gate types.
const (
	TypeAutomated                   = "automated"
	TypeDecision                    = "decision"
	TypeHumanApproval               = "human-approval"
	TypeCheck                       = "check"
	TypeVerificationPlanReview      = "verification-plan-review"
	TypeVerifiedChecks              = "verified-checks"
	TypeUnitProgress                = "unit-progress"
	TypeVerificationCandidateReview = "verification-candidate-review"
	TypeTicketPublication           = "ticket-publication"
	TypeRetrospectiveReview         = "retrospective-review"
	TypePullRequestFeedback         = "pull-request-feedback"
	TypeReviewFollowUp              = "review-follow-up"
)

// Evaluator classifies one gate type into the engine's behaviour (rule 4). A new gate type is a new Evaluator.
type Evaluator interface {
	// Type is the registry key; it must equal GateSpec.type.
	Type() string
	// Behaviour is the engine mechanism the type maps to.
	Behaviour() Behaviour
}

// Registry resolves a gate type to its behaviour. It panics on a nil, unnamed or duplicate evaluator — a programming
// error in the composition root, caught at startup rather than at reconcile time.
type Registry struct {
	mu     sync.RWMutex
	byType map[string]Behaviour
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry {
	return &Registry{byType: map[string]Behaviour{}}
}

// Register adds an evaluator. It panics on a nil evaluator, an empty type or a duplicate type.
func (r *Registry) Register(e Evaluator) {
	if e == nil {
		panic("gate: Register(nil evaluator)")
	}
	typ := e.Type()
	if typ == "" {
		panic("gate: Register with an empty type")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.byType[typ]; ok {
		panic(fmt.Sprintf("gate: duplicate evaluator for type %q", typ))
	}
	r.byType[typ] = e.Behaviour()
}

// Behaviour returns the behaviour a gate type maps to, and whether the type is registered.
func (r *Registry) Behaviour(gateType string) (Behaviour, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	b, ok := r.byType[gateType]
	return b, ok
}

// evaluator is a behaviour-only evaluator (the built-in gate types have no behaviour of their own beyond their class).
type evaluator struct {
	typ string
	b   Behaviour
}

func (e evaluator) Type() string         { return e.typ }
func (e evaluator) Behaviour() Behaviour { return e.b }

// Default returns a registry with the built-in gate types registered. The four types the walking skeleton used
// (automated, decision, human-approval, check) plus the four the real planning workflow needs (ADR-0117 §5):
// verification-plan-review and verification-candidate-review are human reviews with criteria; verified-checks is a check
// gate; unit-progress is the unit completeness barrier. ticket-publication is the service desk's publication review and
// retrospective-review is the retrospective's proposal challenge (ADR-0129 §2); both are human reviews, so each carries
// only the human criteria and approvers (the publication, where there is one, is the stage's publish effect).
func Default() *Registry {
	r := NewRegistry()
	r.Register(evaluator{TypeAutomated, Automated})
	r.Register(evaluator{TypeDecision, Decision})
	r.Register(evaluator{TypeHumanApproval, Approval})
	r.Register(evaluator{TypeCheck, Check})
	r.Register(evaluator{TypeVerificationPlanReview, Approval})
	r.Register(evaluator{TypeVerificationCandidateReview, Approval})
	r.Register(evaluator{TypeVerifiedChecks, Check})
	r.Register(evaluator{TypeUnitProgress, UnitBarrier})
	r.Register(evaluator{TypeTicketPublication, Approval})
	r.Register(evaluator{TypeRetrospectiveReview, Approval})
	// The item's pull request is watched for review feedback, a merge or a close (ADR-0161).
	r.Register(evaluator{TypePullRequestFeedback, Watch})
	// A posted review is watched for the author's replies and new commits, a merge or a close (ADR-0172).
	r.Register(evaluator{TypeReviewFollowUp, Watch})
	return r
}

// TypesWith lists the registered gate types of one behaviour, sorted (e.g. the human-decided Approval gates).
func (r *Registry) TypesWith(b Behaviour) []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var out []string
	for t, tb := range r.byType {
		if tb == b {
			out = append(out, t)
		}
	}
	sort.Strings(out)
	return out
}
