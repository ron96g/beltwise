package agent

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
)

// K8sResolver resolves Agent definitions from the API server (the definition CRD, ADR-0117 §1, AGENTS.md rule 22). It
// reads the `Agent` resources and projects each to the port value. It is the only Agent resolver wired into the control
// plane; a file-backed loader is not an acceptable seam for a kind.
type K8sResolver struct {
	Client client.Client
	// Namespace the Agent resources live in; empty means "default" (the factory runs single-namespace for now).
	Namespace string
}

// Resolve reads the named Agent and projects it to the port value.
func (r *K8sResolver) Resolve(ctx context.Context, name string) (Agent, error) {
	ns := r.Namespace
	if ns == "" {
		ns = "default"
	}
	var a factoryv1.Agent
	if err := r.Client.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, &a); err != nil {
		return Agent{}, fmt.Errorf("resolve agent %q: %w", name, err)
	}
	return fromResource(&a), nil
}

// List reads every Agent definition in the namespace, sorted by name (the run delivery's subagent capability).
func (r *K8sResolver) List(ctx context.Context) ([]Agent, error) {
	ns := r.Namespace
	if ns == "" {
		ns = "default"
	}
	var list factoryv1.AgentList
	if err := r.Client.List(ctx, &list, client.InNamespace(ns)); err != nil {
		return nil, fmt.Errorf("list agents: %w", err)
	}
	out := make([]Agent, 0, len(list.Items))
	for i := range list.Items {
		out = append(out, fromResource(&list.Items[i]))
	}
	slices.SortFunc(out, func(a, b Agent) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

// fromResource projects an Agent resource to the resolver's value.
func fromResource(a *factoryv1.Agent) Agent {
	out := Agent{
		Name:   a.Name,
		Role:   a.Spec.Role,
		Tools:  a.Spec.Tools,
		Mode:   a.Spec.Mode,
		Prompt: a.Spec.Prompt,
	}
	if a.Spec.MaxSteps != nil {
		out.MaxSteps = *a.Spec.MaxSteps
	}
	if a.Spec.Model != nil {
		out.ModelTier = a.Spec.Model.Tier
	}
	if a.Spec.HumanCounterpart != nil {
		out.HumanCounterpart = a.Spec.HumanCounterpart.Role
	}
	for _, ref := range a.Spec.SkillRefs {
		out.SkillRefs = append(out.SkillRefs, ref.Name)
	}
	return out
}
