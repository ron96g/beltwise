package proxy

import (
	"context"
	"fmt"
	"strings"

	"github.com/ron96g/beltwise/controlplane/internal/secret"

	"github.com/ron96g/beltwise/controlplane/internal/modelprovider"
)

// Resolved is the concrete model a request's tier (or agent) resolves to (AGENTS.md rule 17). It is what the proxy
// forwards and records as an observed fact (rule 14).
type Resolved struct {
	// Provider is the ModelProvider definition's name.
	Provider string
	// Model is the concrete model to forward.
	Model string
	// Tier is the run's chosen tier, when the model was chosen for a run (ADR-0181 §2).
	Tier string
	// Family is the model's family (ADR-0181 §3), recorded with each observed call.
	Family string
	// API is the upstream API the model is reached through (ADR-0189 §4); empty means chat completions.
	API string
	// BaseURL is the provider's API base URL (what a real upstream uses).
	BaseURL string
	// SecretRef selects the Secret key holding the provider key; only the reference is here (rule 16).
	SecretRef secret.Ref
}

// ModelResolver resolves a requested model to a concrete one through the ModelProviders (ADR-0116 §2). The proxy is
// the authoritative tier→model resolver: a client requests a tier (or names an agent), never a vendor or model.
type ModelResolver interface {
	Resolve(ctx context.Context, requested string) (Resolved, error)
}

// SecretResolver resolves a secretRef to its value (values never enter a resource; rule 16).
type SecretResolver interface {
	Secret(ctx context.Context, ref secret.Ref) (string, error)
}

// ProviderResolver resolves a requested model through the ModelProvider CRs (ADR-0116 §2). A request `tier:<tier>` maps
// through the provider's `models[tier]`; any other request is treated as an agent name and maps through
// `agentModels[agent]`. Among the providers that map the key and whose secret resolves, the one with `default: true`
// wins, else the first by name (deterministic).
type ProviderResolver struct {
	Providers modelprovider.Lister
	Secrets   SecretResolver
}

// Resolve returns the concrete model the requested tier (or agent) maps to, or a clear error when no provider does.
func (r *ProviderResolver) Resolve(ctx context.Context, requested string) (Resolved, error) {
	if r.Providers == nil {
		return Resolved{}, fmt.Errorf("no model provider resolver is configured")
	}
	providers, err := r.Providers.List(ctx)
	if err != nil {
		return Resolved{}, err
	}
	// `tier:<tier>` selects a tier mapping; anything else names an agent (ADR-0028).
	key, agent := requested, true
	if tier, ok := strings.CutPrefix(requested, "tier:"); ok {
		key, agent = tier, false
	}
	type candidate struct {
		resolved Resolved
		def      bool
	}
	var candidates []candidate
	for _, p := range providers {
		var model string
		var ok bool
		if agent {
			model, ok = p.AgentModels[key]
		} else {
			model, ok = p.Models[key]
		}
		if !ok {
			continue
		}
		// A provider whose key is not present is unusable; skip it (rule 16: the value is never stored).
		if !p.SecretRef.IsZero() && r.Secrets != nil {
			if _, err := r.Secrets.Secret(ctx, p.SecretRef); err != nil {
				continue
			}
		}
		candidates = append(candidates, candidate{
			resolved: Resolved{Provider: p.Name, Model: model, Family: p.Family(model), BaseURL: p.BaseURL, SecretRef: p.SecretRef},
			def:      p.Default,
		})
	}
	if len(candidates) == 0 {
		return Resolved{}, fmt.Errorf("no model provider maps %q", requested)
	}
	for _, c := range candidates {
		if c.def {
			return c.resolved, nil
		}
	}
	return candidates[0].resolved, nil
}
