package proxy

import (
	"context"
	"fmt"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/modelprovider"
)

// RunModelResolver returns the model the control plane chose for a run (ADR-0181 §2): the proxy routes the run's
// token there, whatever model the request names. ok is false when the token is not an AgentRun's or the run has no
// recorded model.
type RunModelResolver interface {
	RunModel(ctx context.Context, run string) (Resolved, bool, error)
}

// AgentRunModels reads a run's status.model and resolves its provider's endpoint and secretRef.
type AgentRunModels struct {
	Runs      client.Reader
	Providers modelprovider.Resolver
	Namespace string
}

// RunModel implements RunModelResolver.
func (a *AgentRunModels) RunModel(ctx context.Context, run string) (Resolved, bool, error) {
	// A subject that is not a resource name (a discussion's, ADR-0191) is never an AgentRun.
	if strings.Contains(run, "/") {
		return Resolved{}, false, nil
	}
	ns := a.Namespace
	if ns == "" {
		ns = "default"
	}
	var ar factoryv1.AgentRun
	if err := a.Runs.Get(ctx, client.ObjectKey{Namespace: ns, Name: run}, &ar); err != nil {
		if apierrors.IsNotFound(err) {
			return Resolved{}, false, nil
		}
		return Resolved{}, false, err
	}
	m := ar.Status.Model
	if m == nil || m.Provider == "" {
		return Resolved{}, false, nil
	}
	p, err := a.Providers.Resolve(ctx, m.Provider)
	if err != nil {
		return Resolved{}, false, fmt.Errorf("run %s: %w", run, err)
	}
	return Resolved{Provider: p.Name, Model: m.Model, Family: m.Family, Tier: m.Tier, API: m.API, BaseURL: p.BaseURL, SecretRef: p.SecretRef}, true, nil
}
