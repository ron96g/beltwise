package sandboxprofile

import (
	"context"
	"fmt"

	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
)

// K8sResolver resolves SandboxProfile definitions from the API server (the definition CRD, ADR-0116 §1, AGENTS.md
// rule 22). It reads the `SandboxProfile` resources and projects them to the port value. It is the only SandboxProfile
// resolver wired into the control plane; a file-backed loader is not an acceptable seam for a kind.
type K8sResolver struct {
	Client client.Client
	// Namespace the SandboxProfile resources live in; empty means "default" (single-namespace for now).
	Namespace string
}

// Resolve reads the named SandboxProfile and projects it to the port value.
func (r *K8sResolver) Resolve(ctx context.Context, name string) (SandboxProfile, error) {
	ns := r.Namespace
	if ns == "" {
		ns = "default"
	}
	var sp factoryv1.SandboxProfile
	if err := r.Client.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, &sp); err != nil {
		return SandboxProfile{}, fmt.Errorf("resolve sandbox profile %q: %w", name, err)
	}
	return fromResource(&sp), nil
}

// fromResource projects a SandboxProfile resource to the resolver's value.
func fromResource(sp *factoryv1.SandboxProfile) SandboxProfile {
	out := SandboxProfile{
		Name:                  sp.Name,
		Image:                 sp.Spec.Image,
		User:                  sp.Spec.User,
		Env:                   sp.Spec.Env,
		AcceptWeakerIsolation: sp.Spec.AcceptWeakerIsolation,
	}
	if iso := sp.Spec.Isolation; iso != nil {
		out.Isolation = Isolation{Class: iso.Class, RuntimeClassName: iso.RuntimeClassName}
	}
	if res := sp.Spec.Resources; res != nil {
		out.Resources = Resources{CPU: res.CPU, Memory: res.Memory, Pids: res.Pids, Timeout: res.Timeout}
	}
	if net := sp.Spec.Network; net != nil {
		out.Network = Network{Mode: net.Mode, Allow: net.Allow}
	}
	if fs := sp.Spec.Filesystem; fs != nil {
		out.Filesystem = Filesystem{Workspace: fs.Workspace, RootReadOnly: fs.RootReadOnly, Tmpfs: fs.Tmpfs}
	}
	for _, c := range sp.Spec.Caches {
		out.Caches = append(out.Caches, Cache{Name: c.Name, Env: c.Env, RunAccess: c.RunAccess})
	}
	for _, t := range sp.Spec.Tools {
		out.Tools = append(out.Tools, Tool{
			Name:     t.Name,
			Provides: t.Provides,
			ViaType:  t.Via.Type,
			With:     t.Via.With.Raw,
		})
	}
	return out
}
