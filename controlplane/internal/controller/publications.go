package controller

import (
	"context"
	"fmt"
	"strings"

	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/outbox"
)

// ownedPublications are the item's live outbound effects (its OutboxMessages; a restart supersedes failed ones).
func (r *WorkItemReconciler) ownedPublications(ctx context.Context, item *factoryv1.WorkItem) ([]factoryv1.OutboxMessage, error) {
	var list factoryv1.OutboxMessageList
	if err := r.List(ctx, &list, client.InNamespace(item.Namespace)); err != nil {
		return nil, err
	}
	var out []factoryv1.OutboxMessage
	for _, m := range list.Items {
		if factoryv1.IsSuperseded(m.Labels) {
			continue
		}
		for _, o := range m.OwnerReferences {
			if o.Kind == "WorkItem" && o.Name == item.Name {
				out = append(out, m)
				break
			}
		}
	}
	return out, nil
}

// failedPublication is the item's first live publication that failed for good, or nil.
func (r *WorkItemReconciler) failedPublication(ctx context.Context, item *factoryv1.WorkItem) (*factoryv1.OutboxMessage, error) {
	msgs, err := r.ownedPublications(ctx, item)
	if err != nil {
		return nil, err
	}
	for i := range msgs {
		if msgs[i].Status.Phase == factoryv1.OutboxFailed {
			return &msgs[i], nil
		}
	}
	return nil, nil
}

// blockOnPublication blocks the item on a failed publication, naming the effect and the reason (ADR-0161 §7); a
// human restarts it once the cause is fixed (the restart supersedes the failed message).
func (r *WorkItemReconciler) blockOnPublication(ctx context.Context, item *factoryv1.WorkItem, m *factoryv1.OutboxMessage) (ctrl.Result, error) {
	reason := m.Status.LastError
	if reason == "" {
		reason = m.Status.Message
	}
	// The item names only the reason's readable first line; the raw details stay on the OutboxMessage (ADR-0165 §2).
	reason, _, _ = strings.Cut(reason, "\n")
	stage := m.Labels[outbox.LabelStage]
	if stage == "" {
		stage = item.Status.Stage
	}
	msg := fmt.Sprintf("publication %s (%s) failed: %s — fix the cause, then restart from %q to publish again", m.Name, m.Spec.Action, reason, stage)
	if item.Status.Phase == phaseBlocked && item.Status.Message == msg {
		return ctrl.Result{}, nil
	}
	item.Status.Phase = phaseBlocked
	item.Status.Message = msg
	return r.updateStatus(ctx, item)
}

// finish ends the item as Done — but never while one of its publications is still being delivered: it then waits
// (the delivery re-triggers the item, which finishes once every publication is delivered; ADR-0161 §7).
func (r *WorkItemReconciler) finish(ctx context.Context, item *factoryv1.WorkItem, message string) (ctrl.Result, error) {
	msgs, err := r.ownedPublications(ctx, item)
	if err != nil {
		return ctrl.Result{}, err
	}
	for _, m := range msgs {
		if m.Status.Phase != factoryv1.OutboxDelivered {
			item.Status.Phase = phaseWaiting
			item.Status.Message = fmt.Sprintf("waiting for publication %s (%s) to be delivered", m.Name, m.Spec.Action)
			setWaiting(item, "publication", item.Status.Stage, "", "")
			return r.updateStatus(ctx, item)
		}
	}
	item.Status.Phase = phaseDone
	item.Status.Message = message
	clearWaiting(item)
	return r.updateStatus(ctx, item)
}
