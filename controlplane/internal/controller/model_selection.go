package controller

import (
	"context"
	"slices"
	"strings"

	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/workflow"
)

// modelSelection is a new run's model-family constraint (ADR-0181 §2, ADR-0188 §1, ADR-0207): the families the live
// runs named by the step's differFrom actually used, for a families-spread branch its slot, and for an each-family
// branch the family it is pinned to and the recorded set. Nil when the step declares none of them.
func (r *WorkItemReconciler) modelSelection(ctx context.Context, item *factoryv1.WorkItem, step workflow.Step, slot int, family string, families []string) (*factoryv1.RunModelSelection, error) {
	if len(step.DifferFrom) == 0 && !step.Spread && !step.EachFamily {
		return nil, nil
	}
	sel := &factoryv1.RunModelSelection{DifferFrom: step.DifferFrom, Spread: step.Spread}
	if step.Spread {
		sel.Slot = int32(slot)
	}
	if step.EachFamily {
		sel.Family, sel.Families = family, families
	}
	avoid, err := r.avoidFamilies(ctx, item, step)
	sel.AvoidFamilies = avoid
	return sel, err
}

// avoidFamilies are the families the live runs named by the step's differFrom actually used (sorted).
func (r *WorkItemReconciler) avoidFamilies(ctx context.Context, item *factoryv1.WorkItem, step workflow.Step) ([]string, error) {
	if len(step.DifferFrom) == 0 {
		return nil, nil
	}
	var runs factoryv1.AgentRunList
	if err := r.List(ctx, &runs, client.InNamespace(item.Namespace)); err != nil {
		return nil, err
	}
	var avoid []string
	for i := range runs.Items {
		run := &runs.Items[i]
		if run.Spec.WorkItemRef.Name != item.Name || factoryv1.IsSuperseded(run.Labels) || run.Status.Model == nil || run.Status.Model.Family == "" {
			continue
		}
		for _, ref := range step.DifferFrom {
			stage, sub, _ := strings.Cut(ref, "/")
			if run.Spec.Stage == stage && (sub == "" || run.Spec.Step == sub) && !slices.Contains(avoid, run.Status.Model.Family) {
				avoid = append(avoid, run.Status.Model.Family)
			}
		}
	}
	slices.Sort(avoid)
	return avoid, nil
}
