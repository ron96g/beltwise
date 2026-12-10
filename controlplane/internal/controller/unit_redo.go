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
	return out, nil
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
	for id := range named {
		out[id] = true
	}
	for changed := true; changed; {
		changed = false
		for _, u := range m.Units {
			if out[u.ID] {
				continue
			}
			for _, dep := range u.DependsOn {
				if out[dep] {
					out[u.ID] = true
					changed = true
					break
				}
			}
		}
	}
	return out
}
