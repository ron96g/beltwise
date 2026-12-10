package source

import (
	"context"
	"fmt"
	"slices"

	"github.com/ron96g/beltwise/controlplane/internal/secret"

	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
)

// Catalog is the capability the source poller needs: resolve a Source and list the Source names (ISP, AGENTS.md
// rule 1). `Names` is deliberately not part of the Resolver port — only the poller lists definitions.
type Catalog interface {
	Resolver
	Names(ctx context.Context) ([]string, error)
}

// K8sResolver resolves Source definitions from the API server (the definition CRD, ADR-0115 §1/§2, AGENTS.md rule 22).
// It reads the `Source` resources and projects them to the same port value the file resolver returned, so the consumers
// (the syncer, the comment handler, the poller) are unchanged. It is the only Source resolver wired into the control
// plane; a file-backed loader is not an acceptable seam for a kind.
type K8sResolver struct {
	Client client.Client
	// Namespace the Source resources live in; empty means "default" (the factory runs single-namespace for now).
	Namespace string
}

// Resolve reads the named Source and projects it to the port value.
func (r *K8sResolver) Resolve(ctx context.Context, name string) (Source, error) {
	var src factoryv1.Source
	if err := r.Client.Get(ctx, client.ObjectKey{Namespace: r.namespace(), Name: name}, &src); err != nil {
		return Source{}, fmt.Errorf("resolve source %q: %w", name, err)
	}
	return fromResource(&src), nil
}

// Names lists the Source resource names, sorted (the poller's listing capability).
func (r *K8sResolver) Names(ctx context.Context) ([]string, error) {
	var list factoryv1.SourceList
	if err := r.Client.List(ctx, &list, client.InNamespace(r.namespace())); err != nil {
		return nil, fmt.Errorf("list sources: %w", err)
	}
	names := make([]string, 0, len(list.Items))
	for _, src := range list.Items {
		names = append(names, src.Name)
	}
	slices.Sort(names)
	return names, nil
}

func (r *K8sResolver) namespace() string {
	if r.Namespace == "" {
		return "default"
	}
	return r.Namespace
}

// fromResource projects a Source resource to the resolver's value: the fields the control plane consumes today.
func fromResource(s *factoryv1.Source) Source {
	out := Source{Name: s.Name, Type: s.Spec.Type}
	if c := s.Spec.Connection; c != nil {
		out.Connection = Connection{URL: c.URL, Repo: c.Repo}
		if c.SecretRef != nil {
			out.Connection.SecretRef = secret.Ref{Namespace: s.Namespace, Name: c.SecretRef.Name, Key: c.SecretRef.Key}
		}
	}
	if sy := s.Spec.Sync; sy != nil {
		out.Sync = Sync{Mode: sy.Mode, PollInterval: sy.PollInterval, Bidirectional: sy.Bidirectional}
		if f := sy.Filter; f != nil {
			out.Sync.Labels = f.Labels
		}
	}
	if d := s.Spec.Defaults; d != nil {
		if d.WorkflowRef != nil {
			out.Defaults.WorkflowRef = d.WorkflowRef.Name
		}
		for _, ref := range d.RepositoryRefs {
			if ref.Name != "" {
				out.Defaults.RepositoryRefs = append(out.Defaults.RepositoryRefs, ref.Name)
			}
		}
	}
	if wb := s.Spec.WriteBack; wb != nil {
		out.WriteBack.ReplyVisibilities = wb.ReplyVisibilities
	}
	return out
}
