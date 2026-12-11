package repository

import (
	"context"
	"fmt"
	"time"

	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/credential"
)

// K8sResolver resolves Repository definitions from the API server (the definition CRD, ADR-0115 §1/§2, AGENTS.md
// rule 22). It reads the `Repository` resources and projects them to the same port value the file resolver returned, so
// the consumers (workspace preparation, checks) are unchanged. It is the only Repository resolver wired into the
// control plane; a file-backed loader is not an acceptable seam for a kind.
type K8sResolver struct {
	Client client.Client
	// Namespace the Repository resources live in; empty means "default" (the factory runs single-namespace for now).
	Namespace string
}

// Resolve reads the named Repository and projects it to the port value.
func (r *K8sResolver) Resolve(ctx context.Context, name string) (Repository, error) {
	ns := r.Namespace
	if ns == "" {
		ns = "default"
	}
	var repo factoryv1.Repository
	if err := r.Client.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, &repo); err != nil {
		return Repository{}, fmt.Errorf("resolve repository %q: %w", name, err)
	}
	return fromResource(&repo), nil
}

// fromResource projects a Repository resource to the resolver's value: the fields the control plane consumes today.
func fromResource(r *factoryv1.Repository) Repository {
	out := Repository{Name: r.Name}
	if r.Spec.Local != nil {
		out.LocalPath = r.Spec.Local.Path
	}
	if r.Spec.Git != nil {
		out.GitURL = r.Spec.Git.URL
		out.DefaultBranch = r.Spec.Git.DefaultBranch
		out.GitCredential = credential.FromCR(r.Namespace, r.Spec.Git.SecretRef, r.Spec.Git.Auth).For(credential.APIBaseFromURL(r.Spec.Git.URL), credential.RepoFromURL(r.Spec.Git.URL))
	}
	if r.Spec.Workspace != nil {
		out.BaseRef = r.Spec.Workspace.BaseRef
		out.Setup = r.Spec.Workspace.Setup
	}
	if r.Spec.SandboxRef != nil {
		out.SandboxRef = r.Spec.SandboxRef.Name
	}
	if len(r.Spec.Checks) > 0 {
		out.Checks = make(map[string]Check, len(r.Spec.Checks))
		for name, c := range r.Spec.Checks {
			out.Checks[name] = Check{Command: c.Command, Description: c.Description, TimeoutMs: c.TimeoutMs, Scoped: c.Scoped, ScopedCommand: c.ScopedCommand}
		}
	}
	if ms := r.Spec.ModuleScope; ms != nil {
		out.ModuleScope = ModuleScope{Type: ms.Type, SharedPaths: ms.SharedPaths, NonBuildPaths: ms.NonBuildPaths, ExtraNonBuildPaths: ms.ExtraNonBuildPaths}
	}
	if v := r.Spec.Verification; v != nil {
		out.MinScope = v.MinScope
	}
	if pr := r.Spec.PullRequests; pr != nil && pr.Feedback != nil {
		out.FeedbackBots = pr.Feedback.AllowedBots
	}
	if pr := r.Spec.PullRequests; pr != nil && pr.Review != nil {
		out.AutoRebase = pr.Review.AutoRebase
		if pr.Review.SettleSeconds != nil {
			out.AutoRebaseSettle = time.Duration(*pr.Review.SettleSeconds) * time.Second
		}
	}
	if refs := r.Spec.ApprovalPolicyRefs; refs != nil {
		out.NarrowsApprovalPolicies, out.ApprovalPolicyRefs = true, *refs
	}
	return out
}
