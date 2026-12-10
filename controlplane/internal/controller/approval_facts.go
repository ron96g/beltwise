package controller

import (
	"context"
	"fmt"

	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/approvalpolicy"
	"github.com/ron96g/beltwise/controlplane/internal/decisions"
	"github.com/ron96g/beltwise/controlplane/internal/evidence"
	"github.com/ron96g/beltwise/controlplane/internal/ingest"
)

// ApprovalFacts reads an approval policy's facts from the control plane's own records (ADR-0180 §2): the change
// between the pinned base and the candidate (numstat, ADR-0153), the newest checks of the candidate, the item's live
// artifacts and its decision ledger. Never an agent's say-so.
type ApprovalFacts struct {
	Client  client.Reader
	Changes ChangeSummarizer
}

// For implements approvalpolicy.FactsSource.
func (a *ApprovalFacts) For(gate approvalpolicy.Gate) approvalpolicy.Facts {
	return &gateFacts{a: a, g: gate}
}

type gateFacts struct {
	a *ApprovalFacts
	g approvalpolicy.Gate
}

func (f *gateFacts) Change(ctx context.Context) (approvalpolicy.Change, error) {
	if f.g.Commit == "" {
		return approvalpolicy.Change{}, fmt.Errorf("no candidate commit")
	}
	if len(f.g.Repositories) != 1 {
		return approvalpolicy.Change{}, fmt.Errorf("the change of %d repositories is not summarised", len(f.g.Repositories))
	}
	if f.a.Changes == nil {
		return approvalpolicy.Change{}, fmt.Errorf("no change summarizer")
	}
	var ws factoryv1.Workspace
	key := types.NamespacedName{Namespace: f.g.Namespace, Name: fmt.Sprintf("%s-%s", f.g.Item, f.g.Repositories[0])}
	if err := f.a.Client.Get(ctx, key, &ws); err != nil {
		return approvalpolicy.Change{}, err
	}
	if ws.Status.BaseCommit == "" {
		return approvalpolicy.Change{}, fmt.Errorf("no pinned base")
	}
	c, err := f.a.Changes.Summarize(ctx, ws.Status.BaseCommit, f.g.Commit)
	if err != nil {
		return approvalpolicy.Change{}, err
	}
	return approvalpolicy.Change{Files: c.Files, Lines: c.Added + c.Deleted, Paths: c.Paths,
		Truncated: c.Truncated || len(c.Paths) > ingest.MaxChangePaths}, nil
}

func (f *gateFacts) Checks(ctx context.Context) ([]approvalpolicy.Check, error) {
	if f.g.Commit == "" {
		return nil, nil
	}
	var list factoryv1.CheckRunList
	if err := f.a.Client.List(ctx, &list, client.InNamespace(f.g.Namespace)); err != nil {
		return nil, err
	}
	var out []approvalpolicy.Check
	for _, cr := range list.Items {
		if cr.Spec.WorkItemRef.Name == f.g.Item && cr.Spec.Commit == f.g.Commit && !factoryv1.IsSuperseded(cr.Labels) &&
			cr.Status.Phase != factoryv1.CheckRunSucceeded && cr.Status.Phase != factoryv1.CheckRunFailed {
			out = append(out, approvalpolicy.Check{Name: cr.Name})
		}
	}
	content, _ := evidence.Build(f.g.Item, f.g.Commit, list.Items, func(*factoryv1.CheckRun) string { return "" })
	for _, c := range content.Checks {
		out = append(out, approvalpolicy.Check{Name: c.Repository + "/" + c.Check, Result: c.Result, Finished: true})
	}
	return out, nil
}

func (f *gateFacts) HasCandidate() bool { return f.g.Commit != "" }

func (f *gateFacts) ChecksDeclared(ctx context.Context) (bool, error) {
	for _, name := range f.g.Repositories {
		var repo factoryv1.Repository
		if err := f.a.Client.Get(ctx, types.NamespacedName{Namespace: f.g.Namespace, Name: name}, &repo); err != nil {
			return false, err
		}
		if len(repo.Spec.Checks) > 0 {
			return true, nil
		}
	}
	return false, nil
}

func (f *gateFacts) Artifact(ctx context.Context, typeNames ...string) (string, bool, error) {
	return f.newest(ctx, nil, typeNames)
}

// ArtifactAt only considers artifacts whose producing run worked on the gate's candidate commit: a verdict on older
// code says nothing about this candidate.
func (f *gateFacts) ArtifactAt(ctx context.Context, typeNames ...string) (string, bool, error) {
	if f.g.Commit == "" {
		return "", false, nil
	}
	return f.newest(ctx, func(a *factoryv1.Artifact) bool {
		if a.Spec.ProducedBy == nil {
			return false
		}
		var run factoryv1.AgentRun
		if err := f.a.Client.Get(ctx, types.NamespacedName{Namespace: f.g.Namespace, Name: a.Spec.ProducedBy.Name}, &run); err != nil {
			return false
		}
		return run.Status.CheckCommit() == f.g.Commit
	}, typeNames)
}

func (f *gateFacts) newest(ctx context.Context, keep func(*factoryv1.Artifact) bool, typeNames []string) (string, bool, error) {
	var list factoryv1.ArtifactList
	if err := f.a.Client.List(ctx, &list, client.InNamespace(f.g.Namespace)); err != nil {
		return "", false, err
	}
	var best *factoryv1.Artifact
	for i := range list.Items {
		a := &list.Items[i]
		if a.Spec.WorkItemRef.Name != f.g.Item || factoryv1.IsSuperseded(a.Labels) {
			continue
		}
		match := false
		for _, t := range typeNames {
			match = match || a.Spec.ArtifactTypeRef.Name == t
		}
		if !match || (keep != nil && !keep(a)) {
			continue
		}
		if best == nil || best.CreationTimestamp.Before(&a.CreationTimestamp) ||
			(best.CreationTimestamp.Equal(&a.CreationTimestamp) && best.Name < a.Name) {
			best = a
		}
	}
	if best == nil {
		return "", false, nil
	}
	return best.Spec.Content, true, nil
}

func (f *gateFacts) Ledger(ctx context.Context) (decisions.Ledger, error) {
	var list factoryv1.ClarificationList
	if err := f.a.Client.List(ctx, &list, client.InNamespace(f.g.Namespace)); err != nil {
		return nil, err
	}
	return decisions.Build(f.g.Item, list.Items), nil
}
