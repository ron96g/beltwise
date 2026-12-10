package controller

import (
	"context"

	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
)

// chatAskLabel marks a pre-ADR-0144 ask run the console created. Asks are no longer runs (ADR-0144 §6); an artifact
// such a run published is not an output of the item, so it is labelled superseded — kept as history, never deleted.
const chatAskLabel = "factory.ai-dlc.io/chat-ask"

func (r *WorkItemReconciler) supersedeAskOutputs(ctx context.Context, item *factoryv1.WorkItem) error {
	var list factoryv1.ArtifactList
	if err := r.List(ctx, &list, client.InNamespace(item.Namespace)); err != nil {
		return err
	}
	for i := range list.Items {
		a := &list.Items[i]
		if a.Spec.WorkItemRef.Name != item.Name || a.Spec.ProducedBy == nil || factoryv1.IsSuperseded(a.Labels) {
			continue
		}
		var run factoryv1.AgentRun
		if err := r.Get(ctx, client.ObjectKey{Namespace: item.Namespace, Name: a.Spec.ProducedBy.Name}, &run); err != nil {
			continue
		}
		if run.Labels[chatAskLabel] != "true" {
			continue
		}
		patch := client.MergeFrom(a.DeepCopy())
		if a.Labels == nil {
			a.Labels = map[string]string{}
		}
		a.Labels[factoryv1.ArtifactSupersededLabel] = "true"
		if err := r.Patch(ctx, a, patch); err != nil {
			return err
		}
	}
	return nil
}

// supersedeUnitReviews supersedes the per-Unit review Approvals of ADR-0147 §4, which ADR-0153 removed: a Unit is ready
// on its checks, so a pending review must no longer hold the item. Labelled (history kept), never decided.
func (r *WorkItemReconciler) supersedeUnitReviews(ctx context.Context, item *factoryv1.WorkItem) error {
	var list factoryv1.ApprovalList
	if err := r.List(ctx, &list, client.InNamespace(item.Namespace)); err != nil {
		return err
	}
	for i := range list.Items {
		a := &list.Items[i]
		if a.Spec.WorkItemRef.Name != item.Name || a.Spec.Unit == "" || factoryv1.IsSuperseded(a.Labels) {
			continue
		}
		patch := client.MergeFrom(a.DeepCopy())
		if a.Labels == nil {
			a.Labels = map[string]string{}
		}
		a.Labels[factoryv1.ArtifactSupersededLabel] = "true"
		if err := r.Patch(ctx, a, patch); err != nil {
			return err
		}
	}
	return nil
}
