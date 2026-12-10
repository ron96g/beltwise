// Package modelprovider resolves a ModelProvider definition to the tier→model mapping it declares (ADR-0116 §1/§2).
//
// A ModelProvider is a definition CRD resolved from the API server (AGENTS.md rule 22). Agents and chat clients request
// a model *tier* (or name an agent); the model proxy resolves the request to a concrete model through this port
// (rule 17). The concrete adapter (K8sResolver) is wired only in the composition root (AGENTS.md rule 3).
package modelprovider

import (
	"context"

	"github.com/ron96g/beltwise/controlplane/internal/secret"
)

// ModelProvider is a resolved ModelProvider definition: how a model tier maps to a vendor's models.
type ModelProvider struct {
	// Name is the definition's metadata.name.
	Name string
	// Type is the provider's protocol (e.g. openai-compatible, anthropic).
	Type string
	// BaseURL is the provider's API base URL.
	BaseURL string
	// SecretRef selects the Secret key holding the provider key (namespace = the provider's); zero when none.
	SecretRef secret.Ref
	// Models maps a model tier to its first concrete model (the single-model view the agent-name resolution keeps).
	Models map[string]string
	// Tiers maps a model tier to its candidates, each tagged with its model family (ADR-0181 §1); a tier authored as
	// a plain string is one candidate of family Name. Nil falls back to Models.
	Tiers map[string][]Candidate
	// AgentModels maps an agent name to a concrete model, overriding the tier for that agent (ADR-0028).
	AgentModels map[string]string
	// Default marks the preferred provider when several secrets resolve (ADR-0014).
	Default bool
	// Catalog names the registered model catalog for this provider (ADR-0189 §1); empty means none.
	Catalog string
}

// Candidate is one model a tier may resolve to and its model family (ADR-0181 §1).
type Candidate struct {
	Model  string
	Family string
}

// Candidates returns a tier's candidates: Tiers when set, else the Models entry as one candidate of the provider's
// own family.
func (p ModelProvider) Candidates(tier string) []Candidate {
	if p.Tiers != nil {
		return p.Tiers[tier]
	}
	if m, ok := p.Models[tier]; ok {
		return []Candidate{{Model: m, Family: p.Name}}
	}
	return nil
}

// Family is the family of model in the provider's candidates, else the provider's name.
func (p ModelProvider) Family(model string) string {
	for _, cs := range p.Tiers {
		for _, c := range cs {
			if c.Model == model {
				return c.Family
			}
		}
	}
	return p.Name
}

// Resolver resolves a ModelProvider definition by name. Implementations: K8sResolver (from the API server, the
// definition CRD), and a memory resolver in tests.
type Resolver interface {
	Resolve(ctx context.Context, name string) (ModelProvider, error)
}

// Lister lists every ModelProvider, so the model proxy can consider every provider when resolving a tier (ISP,
// AGENTS.md rule 1). It is deliberately narrower than Resolver: the proxy resolves a tier across *all* providers, so
// it needs only `List`, never `Resolve` by name.
type Lister interface {
	List(ctx context.Context) ([]ModelProvider, error)
}
