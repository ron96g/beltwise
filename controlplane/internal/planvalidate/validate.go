// Package planvalidate validates a plan's artifacts at publish (ADR-0147) with the same rules the engine applies at
// implement: a `units-of-work` manifest (internal/units) and the named checks of a `validation-plan`, against the item's
// repositories' declared readiness checks. A violation is a structured repair error the planner fixes before any gate.
package planvalidate

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/artifact"
	"github.com/ron96g/beltwise/controlplane/internal/decisions"
	"github.com/ron96g/beltwise/controlplane/internal/obligations"
	"github.com/ron96g/beltwise/controlplane/internal/repository"
	"github.com/ron96g/beltwise/controlplane/internal/units"
)

const (
	UnitsOfWork        = "units-of-work"
	ValidationPlan     = "validation-plan"
	ImplementationPlan = "implementation-plan"
	CodeReviewReport   = "code-review-report"
	// RetrospectiveReport carries a decision sheet of action items (ADR-0196 §2).
	RetrospectiveReport = "retrospective-report"
)

// Validator validates the plan artifacts of one run against its item's repositories.
type Validator struct {
	Client       client.Client
	Repositories repository.Resolver
}

func repoNames(item *factoryv1.WorkItem) []string {
	out := make([]string, 0, len(item.Spec.RepositoryRefs))
	for _, r := range item.Spec.RepositoryRefs {
		out = append(out, r.Name)
	}
	return out
}

// sibling returns the live artifact of a type the same run already published, if any.
func (v *Validator) sibling(ctx context.Context, run *factoryv1.AgentRun, typ string) (string, bool, error) {
	var a factoryv1.Artifact
	err := v.Client.Get(ctx, client.ObjectKey{Namespace: run.Namespace, Name: artifact.Name(run.Name, typ)}, &a)
	if apierrors.IsNotFound(err) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return a.Spec.Content, !factoryv1.IsSuperseded(a.Labels), nil
}

// Validate checks a units-of-work or validation-plan content; any other type has nothing to check.
func (v *Validator) Validate(ctx context.Context, item *factoryv1.WorkItem, run *factoryv1.AgentRun, typ, content string) ([]string, map[string]any, error) {
	if typ == CodeReviewReport {
		// ADR-0153: the code review assesses every manual obligation of the item.
		var list factoryv1.ArtifactList
		if err := v.Client.List(ctx, &list, client.InNamespace(item.Namespace)); err != nil {
			return nil, nil, err
		}
		out := obligations.Unassessed(obligations.ForItem(list.Items, item.Name), content)
		// ADR-0179 §2: a finding's `units` name Units of the item's units-of-work manifest.
		out = append(out, unknownFindingUnits(list.Items, item.Name, content)...)
		return out, map[string]any{
			"repair": "assess every manual obligation of your review-obligations input in `obligations`, name only Units of the item's units-of-work manifest in `findings[].units`, and publish again"}, nil
	}
	if typ == ImplementationPlan || typ == RetrospectiveReport {
		// ADR-0149 §3: a decided decision is never re-opened, and `resolved` records exactly what the human decided.
		var list factoryv1.ClarificationList
		if err := v.Client.List(ctx, &list, client.InNamespace(item.Namespace)); err != nil {
			return nil, nil, err
		}
		ledger := decisions.Build(item.Name, list.Items)
		return decisions.Validate(content, ledger), map[string]any{"decided": ledger,
			"repair": "keep only open decisions in `decisions`; record every decided one under `resolved` verbatim from your decision-ledger input; publish again"}, nil
	}
	allowed, err := units.BuildAllowlist(ctx, v.Repositories, repoNames(item))
	if err != nil {
		return nil, nil, err
	}
	details := map[string]any{"declaredChecks": allowed.Declared()}
	switch typ {
	case UnitsOfWork:
		m, perr := units.ParseUnitManifest(content, nil, allowed)
		if perr != nil {
			return []string{perr.Error()}, details, nil
		}
		if vpContent, ok, err := v.sibling(ctx, run, ValidationPlan); err != nil {
			return nil, nil, err
		} else if ok {
			if vp, err := units.ParseValidationPlan(vpContent); err == nil {
				return units.CheckManualReviews(m, vp), details, nil
			}
		}
		return nil, details, nil
	case ValidationPlan:
		vp, perr := units.ParseValidationPlan(content)
		if perr != nil {
			return []string{perr.Error()}, details, nil
		}
		out := append(units.CheckValidationPlan(vp, allowed), units.CheckReferences(vp)...)
		if mContent, ok, err := v.sibling(ctx, run, UnitsOfWork); err != nil {
			return nil, nil, err
		} else if ok {
			if m, err := units.ParseUnitManifest(mContent, nil, units.Allowlist{}); err == nil {
				out = append(out, units.CheckManualReviews(m, vp)...)
			}
		}
		return out, details, nil
	}
	return nil, nil, nil
}

// unknownFindingUnits lists the findings whose `units` name a Unit the item's newest live units-of-work manifest does
// not declare. An item without a manifest declares no Unit, so any named Unit is refused.
func unknownFindingUnits(artifacts []factoryv1.Artifact, item, content string) []string {
	var report struct {
		Findings []struct {
			Units []string `json:"units"`
		} `json:"findings"`
	}
	if json.Unmarshal([]byte(content), &report) != nil {
		return nil
	}
	known := map[string]bool{}
	var newest *factoryv1.Artifact
	for i := range artifacts {
		a := &artifacts[i]
		if a.Spec.WorkItemRef.Name != item || a.Spec.ArtifactTypeRef.Name != UnitsOfWork || factoryv1.IsSuperseded(a.Labels) {
			continue
		}
		if newest == nil || a.CreationTimestamp.After(newest.CreationTimestamp.Time) {
			newest = a
		}
	}
	if newest != nil {
		if m, err := units.ParseUnitManifest(newest.Spec.Content, nil, units.Allowlist{}); err == nil {
			for _, u := range m.Units {
				known[u.ID] = true
			}
		}
	}
	var out []string
	for i, f := range report.Findings {
		for _, id := range f.Units {
			if !known[id] {
				ids := make([]string, 0, len(known))
				for k := range known {
					ids = append(ids, k)
				}
				sort.Strings(ids)
				out = append(out, fmt.Sprintf("findings[%d].units: %q is not a Unit of the item's units-of-work manifest (Units: %s)", i, id, strings.Join(ids, ", ")))
			}
		}
	}
	return out
}
