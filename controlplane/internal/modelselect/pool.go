package modelselect

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/ron96g/beltwise/controlplane/internal/modelcatalog"
	"github.com/ron96g/beltwise/controlplane/internal/modelprovider"
	"github.com/ron96g/beltwise/controlplane/internal/secret"
)

// SecretResolver resolves a provider's secretRef; a provider whose secret does not resolve is unusable.
type SecretResolver interface {
	Secret(ctx context.Context, ref secret.Ref) (string, error)
}

// ProviderPool is the Pool over every usable ModelProvider (ADR-0181 §1): defaults first, then by name; a family
// already offered by an earlier provider is dropped from a later one.
type ProviderPool struct {
	Providers modelprovider.Lister
	Secrets   SecretResolver
	// Catalog lists which APIs each provider's models support (ADR-0189 §2); nil keeps every candidate.
	Catalog modelcatalog.Catalog
	// Probe confirms a listed model is served to the factory's identity (ADR-0189 §2); nil trusts the listing.
	Probe modelcatalog.Prober
	// Serves are the APIs the model proxy can call, in preference order; empty means chat-completions.
	Serves []modelcatalog.API
}

// Candidates implements Pool.
func (p *ProviderPool) Candidates(ctx context.Context, tier string) (PoolResult, error) {
	var res PoolResult
	providers, err := p.Providers.List(ctx)
	if err != nil {
		return res, err
	}
	providers = slices.Clone(providers)
	// Name order first, then defaults first (stable), so the pool — and a spread over it — is deterministic.
	slices.SortFunc(providers, func(a, b modelprovider.ModelProvider) int { return strings.Compare(a.Name, b.Name) })
	slices.SortStableFunc(providers, func(a, b modelprovider.ModelProvider) int {
		switch {
		case a.Default == b.Default:
			return 0
		case a.Default:
			return -1
		default:
			return 1
		}
	})
	var out []Candidate
	serves := p.Serves
	if len(serves) == 0 {
		serves = []modelcatalog.API{modelcatalog.ChatCompletions}
	}
	taken := map[string]string{}
	for _, mp := range providers {
		cands := mp.Candidates(tier)
		if len(cands) == 0 {
			continue
		}
		if !mp.SecretRef.IsZero() && p.Secrets != nil {
			if _, err := p.Secrets.Secret(ctx, mp.SecretRef); err != nil {
				continue
			}
		}
		var apis map[string][]modelcatalog.API
		if p.Catalog != nil {
			var err error
			apis, err = p.Catalog.APIs(ctx, mp)
			if err != nil && !errors.Is(err, modelcatalog.ErrNoCatalog) {
				res.CatalogErrors = append(res.CatalogErrors, CatalogError{Provider: mp.Name, Err: err})
			}
			if err != nil {
				apis = nil
			}
		}
		for _, c := range cands {
			cand := Candidate{Provider: mp.Name, Type: mp.Type, BaseURL: mp.BaseURL, SecretRef: mp.SecretRef, Model: c.Model, Family: c.Family}
			if apis != nil {
				modelAPIs, listed := apis[c.Model]
				// The first served API the model supports, in the proxy's preference order (ADR-0189 §4).
				idx := slices.IndexFunc(serves, func(a modelcatalog.API) bool { return slices.Contains(modelAPIs, a) })
				if !listed || idx < 0 {
					d := Dropped{Candidate: cand, Listed: listed}
					for _, a := range modelAPIs {
						d.APIs = append(d.APIs, string(a))
					}
					res.Dropped = append(res.Dropped, d)
					continue
				}
				cand.API = string(serves[idx])
				if p.Probe != nil {
					var u *modelcatalog.Unreachable
					switch err := p.Probe.Probe(ctx, mp, c.Model, serves[idx]); {
					case errors.As(err, &u):
						d := Dropped{Candidate: cand, Listed: true, Detail: u.Detail}
						for _, a := range modelAPIs {
							d.APIs = append(d.APIs, string(a))
						}
						res.Dropped = append(res.Dropped, d)
						continue
					case err != nil:
						res.CatalogErrors = append(res.CatalogErrors, CatalogError{Provider: mp.Name, Model: c.Model, Err: err})
					}
				}
			}
			if owner, ok := taken[c.Family]; ok && owner != mp.Name {
				continue
			}
			taken[c.Family] = mp.Name
			out = append(out, cand)
		}
	}
	res.Candidates = out
	if len(out) == 0 {
		return res, fmt.Errorf("no usable model provider maps tier %q", tier)
	}
	return res, nil
}
