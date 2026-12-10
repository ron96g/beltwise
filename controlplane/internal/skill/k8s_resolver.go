package skill

import (
	"context"
	"fmt"

	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
)

// K8sResolver resolves Skill definitions from the API server (the definition CRD, ADR-0117 §1, AGENTS.md rule 22). It
// reads the `Skill` resources and projects each to the port value. It is the only Skill resolver wired into the control
// plane; a file-backed loader is not an acceptable seam for a kind.
type K8sResolver struct {
	Client client.Client
	// Namespace the Skill resources live in; empty means "default" (the factory runs single-namespace for now).
	Namespace string
}

// Resolve reads the named Skill and projects it to the port value.
func (r *K8sResolver) Resolve(ctx context.Context, name string) (Skill, error) {
	var s factoryv1.Skill
	if err := r.Client.Get(ctx, client.ObjectKey{Namespace: r.namespace(), Name: name}, &s); err != nil {
		return Skill{}, fmt.Errorf("resolve skill %q: %w", name, err)
	}
	return fromResource(&s), nil
}

func (r *K8sResolver) namespace() string {
	if r.Namespace == "" {
		return "default"
	}
	return r.Namespace
}

// fromResource projects a Skill resource to the resolver's value.
func fromResource(s *factoryv1.Skill) Skill {
	return Skill{Name: s.Name, Description: s.Spec.Description, Instructions: s.Spec.Instructions}
}
