package modelprovider

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/ron96g/beltwise/controlplane/internal/secret"

	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
)

// K8sResolver resolves ModelProvider definitions from the API server (the definition CRD, ADR-0116 §1, AGENTS.md
// rule 22). It reads the `ModelProvider` resources and projects them to the port value. It is the only ModelProvider
// resolver wired into the control plane; a file-backed loader is not an acceptable seam for a kind.
type K8sResolver struct {
	Client client.Client
	// Namespace the ModelProvider resources live in; empty means "default" (the factory runs single-namespace for now).
	Namespace string
}

// Resolve reads the named ModelProvider and projects it to the port value.
func (r *K8sResolver) Resolve(ctx context.Context, name string) (ModelProvider, error) {
	var mp factoryv1.ModelProvider
	if err := r.Client.Get(ctx, client.ObjectKey{Namespace: r.namespace(), Name: name}, &mp); err != nil {
		return ModelProvider{}, fmt.Errorf("resolve model provider %q: %w", name, err)
	}
	return fromResource(&mp), nil
}

// List reads every ModelProvider, sorted by name (deterministic, so the proxy's selection is reproducible).
func (r *K8sResolver) List(ctx context.Context) ([]ModelProvider, error) {
	var list factoryv1.ModelProviderList
	if err := r.Client.List(ctx, &list, client.InNamespace(r.namespace())); err != nil {
		return nil, fmt.Errorf("list model providers: %w", err)
	}
	out := make([]ModelProvider, 0, len(list.Items))
	for i := range list.Items {
		out = append(out, fromResource(&list.Items[i]))
	}
	slices.SortFunc(out, func(a, b ModelProvider) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

func (r *K8sResolver) namespace() string {
	if r.Namespace == "" {
		return "default"
	}
	return r.Namespace
}

// fromResource projects a ModelProvider resource to the resolver's value.
func fromResource(mp *factoryv1.ModelProvider) ModelProvider {
	out := ModelProvider{
		Name:        mp.Name,
		Type:        mp.Spec.Type,
		BaseURL:     mp.Spec.BaseURL,
		AgentModels: mp.Spec.AgentModels,
		Default:     mp.Spec.Default,
		Catalog:     mp.Spec.Catalog,
	}
	if len(mp.Spec.Models) > 0 {
		out.Models = map[string]string{}
		out.Tiers = map[string][]Candidate{}
		for tier, tm := range mp.Spec.Models {
			for _, c := range tm.List(mp.Name) {
				out.Tiers[tier] = append(out.Tiers[tier], Candidate{Model: c.Model, Family: c.Family})
			}
			if cs := out.Tiers[tier]; len(cs) > 0 {
				out.Models[tier] = cs[0].Model
			}
		}
	}
	if mp.Spec.SecretRef != nil {
		out.SecretRef = secret.Ref{Namespace: mp.Namespace, Name: mp.Spec.SecretRef.Name, Key: mp.Spec.SecretRef.Key}
	}
	return out
}
