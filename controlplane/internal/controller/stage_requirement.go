package controller

import (
	"context"
	"strconv"

	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/workflow"
)

// inputAvailability says whether a produced input would have content for the item (rule 4: keyed by ArtifactType).
// A type without an entry is available when the item has a live artifact of it.
type inputAvailability func(ctx context.Context, c client.Reader, item *factoryv1.WorkItem) (bool, error)

var availableInputs = map[string]inputAvailability{}

// unmetRequirement reports whether one of the stage's required inputs is unavailable (ADR-0196 §7). A stage that has
// already started a run this round is never skipped (the requirement held when it started).
func (r *WorkItemReconciler) unmetRequirement(ctx context.Context, item *factoryv1.WorkItem, stage workflow.Stage) (bool, error) {
	if stage.Requires == nil {
		return false, nil
	}
	var runs factoryv1.AgentRunList
	if err := r.List(ctx, &runs, client.InNamespace(item.Namespace)); err != nil {
		return false, err
	}
	for _, run := range runs.Items {
		if run.Spec.WorkItemRef.Name == item.Name && run.Spec.Stage == stage.Name && !factoryv1.IsSuperseded(run.Labels) &&
			run.Labels[factoryv1.RunRoundLabel] == strconv.Itoa(int(item.Status.Round)) {
			return false, nil
		}
	}
	var artifacts *factoryv1.ArtifactList
	for _, typ := range stage.Requires.Inputs {
		if probe := availableInputs[typ]; probe != nil {
			ok, err := probe(ctx, r.Client, item)
			if err != nil || !ok {
				return !ok, err
			}
			continue
		}
		if artifacts == nil {
			artifacts = &factoryv1.ArtifactList{}
			if err := r.List(ctx, artifacts, client.InNamespace(item.Namespace)); err != nil {
				return false, err
			}
		}
		found := false
		for _, a := range artifacts.Items {
			if a.Spec.WorkItemRef.Name == item.Name && a.Spec.ArtifactTypeRef.Name == typ && !factoryv1.IsSuperseded(a.Labels) {
				found = true
				break
			}
		}
		if !found {
			return true, nil
		}
	}
	return false, nil
}

// skipStage follows an unmet requirement's route without running the stage.
func (r *WorkItemReconciler) skipStage(ctx context.Context, item *factoryv1.WorkItem, stage workflow.Stage) (ctrl.Result, error) {
	rq := stage.Requires
	msg := rq.Message
	if msg == "" {
		msg = "stage " + stage.Name + " skipped: a required input is unavailable"
	}
	switch {
	case rq.Otherwise.Close:
		item.Status.Phase = phaseClosed
		item.Status.Message = msg
		return r.updateStatus(ctx, item)
	case rq.Otherwise.End:
		return r.finish(ctx, item, msg)
	}
	return r.enterStage(ctx, item, rq.Otherwise.Next, "skipped")
}
