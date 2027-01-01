package controller

import (
	"context"
	"encoding/json"
	"strconv"

	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/units"
)

// unitRedo is the set of Units a re-entry of the Unit stage redoes (ADR-0179 §3). The zero value (the first visit)
// redoes nothing beyond what the ledger finds not ready.
type unitRedo struct {
	Units map[string]bool
	// ReportType is the ArtifactType of the report that triggered the re-entry, delivered to each redo attempt.
	ReportType string
}

// unitRedo derives, from the item's resources (rule 6), which Units this visit of the Unit stage redoes. It is a
// re-entry when the stage has live Unit runs of an earlier round. The triggering report is a live artifact produced by a
// run of the previous round (the visit that sent the item back) that carries `findings[]`: the Units its blocking
// findings name, plus their downstream Units, are redone; a blocking finding naming no Unit, or no such report (a
// human reject), redoes every Unit.
func (r *WorkItemReconciler) unitRedo(ctx context.Context, item *factoryv1.WorkItem, stage string, manifest units.Manifest) (unitRedo, error) {
	// A review re-entry's redo set is persisted on the status so a human Retry during the redo keeps the remaining set
	// and the triggering report (ADR-0178 §2).
	if ur := item.Status.UnitRedo; ur != nil && ur.Stage == stage && ur.Round == item.Status.Round {
		return unitRedo{Units: stringSet(ur.Units), ReportType: ur.ReportType}, nil
	}
	// A human Unit retry enters its own round with the target already superseded: the normal ledger applies, so the
	// Units it does not reach keep their ready state (ADR-0178 §2).
	if item.Status.UnitRetry != nil && item.Status.UnitRetry.Round == item.Status.Round {
		return unitRedo{}, nil
	}
	var runs factoryv1.AgentRunList
	if err := r.List(ctx, &runs, client.InNamespace(item.Namespace)); err != nil {
		return unitRedo{}, err
	}
	round := strconv.Itoa(int(item.Status.Round))
	previous := strconv.Itoa(int(item.Status.Round) - 1)
	revisit := false
	producers := map[string]bool{}
	for _, run := range runs.Items {
		if run.Spec.WorkItemRef.Name != item.Name || factoryv1.IsSuperseded(run.Labels) {
			continue
		}
		label := run.Labels[factoryv1.RunRoundLabel]
		if run.Spec.Stage == stage && run.Spec.Unit != "" && label != "" && label != round {
			revisit = true
		}
		if label == previous && run.Spec.Stage != stage {
			producers[run.Name] = true
		}
	}
	if !revisit {
		return unitRedo{}, nil
	}
	var artifacts factoryv1.ArtifactList
	if err := r.List(ctx, &artifacts, client.InNamespace(item.Namespace)); err != nil {
		return unitRedo{}, err
	}
	var report *factoryv1.Artifact
	var findings []reviewFinding
	for i := range artifacts.Items {
		a := &artifacts.Items[i]
		if a.Spec.WorkItemRef.Name != item.Name || factoryv1.IsSuperseded(a.Labels) || a.Spec.ProducedBy == nil || !producers[a.Spec.ProducedBy.Name] {
			continue
		}
		var body struct {
			Findings *[]reviewFinding `json:"findings"`
		}
		if json.Unmarshal([]byte(a.Spec.Content), &body) != nil || body.Findings == nil {
			continue
		}
		if report == nil || a.CreationTimestamp.After(report.CreationTimestamp.Time) ||
			(a.CreationTimestamp.Equal(&report.CreationTimestamp) && a.Name > report.Name) {
			report, findings = a, *body.Findings
		}
	}
	out := unitRedo{}
	if report != nil {
		out.ReportType = report.Spec.ArtifactTypeRef.Name
	}
	out.Units = redoSet(manifest, findings, report != nil)
	rt := ""
	if report != nil {
		rt = report.Spec.ArtifactTypeRef.Name
	}
	unitsList := make([]string, 0, len(out.Units))
	for _, u := range manifest.Units {
		if out.Units[u.ID] {
			unitsList = append(unitsList, u.ID)
		}
	}
	item.Status.UnitRedo = &factoryv1.UnitRedoStatus{Stage: stage, Round: item.Status.Round, ReportType: rt, Units: unitsList}
	return out, nil
}

func stringSet(list []string) map[string]bool {
	out := make(map[string]bool, len(list))
	for _, s := range list {
		out[s] = true
	}
	return out
}

// reviewFinding is the part of a review finding the engine reads: its severity and the Units it names.
type reviewFinding struct {
	Severity string   `json:"severity"`
	Units    []string `json:"units"`
}

// redoSet is the Units named by the blocking findings plus everything downstream of them in the dependency graph;
// every Unit when there is no report, no blocking finding, or a blocking finding that names no known Unit.
func redoSet(m units.Manifest, findings []reviewFinding, haveReport bool) map[string]bool {
	known := map[string]bool{}
	for _, u := range m.Units {
		known[u.ID] = true
	}
	named := map[string]bool{}
	all := !haveReport
	blocking := 0
	for _, f := range findings {
		if f.Severity != "blocking" {
			continue
		}
		blocking++
		hit := false
		for _, id := range f.Units {
			if known[id] {
				named[id] = true
				hit = true
			}
		}
		if !hit {
			all = true
		}
	}
	if blocking == 0 {
		all = true
	}
	out := map[string]bool{}
	if all {
		for id := range known {
			out[id] = true
		}
		return out
	}
	// Downstream: a Unit depending (transitively) on a redone Unit is redone too; the manifest is acyclic.
	roots := make([]string, 0, len(named))
	for id := range named {
		roots = append(roots, id)
	}
	return unitClosure(m, roots)
}
