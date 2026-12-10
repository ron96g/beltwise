// Package modelselect chooses a run's concrete model from a tier's candidate pool, honouring a model-family
// constraint (ADR-0181, ADR-0188). The pool is built from the usable ModelProviders; the selector is pure. Both are
// wired in the composition root (rule 3).
package modelselect

import (
	"context"

	"github.com/ron96g/beltwise/controlplane/internal/secret"
)

// Candidate is one model of a tier's pool and the provider that serves it.
type Candidate struct {
	Provider  string
	Type      string
	BaseURL   string
	SecretRef secret.Ref
	Model     string
	Family    string
	// API is the upstream API the proxy reaches the model through (ADR-0189 §4); empty means chat-completions (no
	// catalog).
	API string
}

// Pool builds a tier's candidate pool (ADR-0181 §1): ordered, every candidate carrying its provider.
type Pool interface {
	Candidates(ctx context.Context, tier string) (PoolResult, error)
}

// PoolResult is a tier's pool and what was left out of it (ADR-0189 §2/§3).
type PoolResult struct {
	Candidates []Candidate
	// Dropped are candidates the provider's model catalog says the proxy cannot call.
	Dropped []Dropped
	// CatalogErrors are providers whose catalog failed; their candidates were kept (fail open).
	CatalogErrors []CatalogError
}

// Dropped is a candidate left out of the pool and why.
type Dropped struct {
	Candidate Candidate
	// APIs the catalog lists for the model; nil when the provider does not list the model at all.
	APIs   []string
	Listed bool
	// Detail is the provider's refusal when a listed model failed its reachability probe (redacted, first line).
	Detail string
}

// CatalogError is a provider whose catalog (or a model's probe) could not be read.
type CatalogError struct {
	Provider string
	// Model is set when the failure was a model's probe.
	Model string
	Err   error
}

// Constraint is what a run's choice must respect.
type Constraint struct {
	// Avoid are the families of the runs the step differs from.
	Avoid []string
	// Spread assigns Slot round-robin over the remaining families (a fan-out branch).
	Spread bool
	Slot   int
	// Family pins the run to one family of an each-family fan-out's recorded Families (ADR-0207).
	Family   string
	Families []string
}

// Diversity is whether a constraint was met.
type Diversity string

const (
	Met           Diversity = "met"
	Unmet         Diversity = "unmet"
	Unconstrained Diversity = "unconstrained"
)

// Choice is the selected candidate and how the constraint fared.
type Choice struct {
	Candidate Candidate
	Diversity Diversity
	Reason    string
}

// Selector chooses a candidate from a non-empty pool. Implementations are pure: the same input gives the same choice.
type Selector interface {
	Select(pool []Candidate, c Constraint) Choice
}
