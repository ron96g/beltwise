package controller

import (
	"context"
	"fmt"
	"regexp"
	"strconv"

	corev1 "k8s.io/api/core/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/gate"
	"github.com/ron96g/beltwise/controlplane/internal/workflow"
)

var roundNameRe = regexp.MustCompile(`-r([0-9]+)(?:-|$)`)

// nameRound is the stage-visit round encoded in a deterministic child name (`…-r<round>[-…]`), 0 when none.
func nameRound(name string) int32 {
	ms := roundNameRe.FindAllStringSubmatch(name, -1)
	if len(ms) == 0 {
		return 0
	}
	n, _ := strconv.Atoi(ms[len(ms)-1][1])
	return int32(n)
}

// belongsToRound reports whether a child name belongs to the item's current round (a name with no round marker is
// round-agnostic and included).
func belongsToRound(name string, round int32) bool {
	r := nameRound(name)
	return r == 0 || r == round
}

// checkStall is the per-reconcile stall check (ADR-0178 §3): an item that is not terminal, not Blocked and not waiting
// at an open Approval, Clarification or watch gate, with nothing of its current round pending (no running or queued
// run or check, no undelivered outbox message), is stalled. It is classified (a missing output as agent, a missing
// child as infrastructure) and acted on — recorded as a Warning event and on the item's status, never waited on.
func (r *WorkItemReconciler) checkStall(ctx context.Context, item *factoryv1.WorkItem, compiled *workflow.Compiled, stage workflow.Stage) (res ctrl.Result, handled bool, err error) {
	switch item.Status.Phase {
	case phaseDone, phaseClosed, phaseFailed, phaseBlocked:
		return ctrl.Result{}, false, nil
	}
	if stage.GateBehaviour == gate.Watch {
		return ctrl.Result{}, false, nil
	}
	open, err := r.hasLiveGateFor(ctx, item, stage.Name)
	if err != nil || open {
		return ctrl.Result{}, false, err
	}
	pending, err := r.hasPendingWork(ctx, item)
	if err != nil || pending {
		return ctrl.Result{}, false, err
	}

	round := strconv.Itoa(int(item.Status.Round))
	var runs factoryv1.AgentRunList
	if err := r.List(ctx, &runs, client.InNamespace(item.Namespace)); err != nil {
		return ctrl.Result{}, false, err
	}
	var currentRuns []*factoryv1.AgentRun
	for i := range runs.Items {
		run := &runs.Items[i]
		if run.Spec.WorkItemRef.Name != item.Name || factoryv1.IsSuperseded(run.Labels) {
			continue
		}
		if run.Spec.Stage == stage.Name && run.Labels[factoryv1.RunRoundLabel] == round {
			currentRuns = append(currentRuns, run)
		}
	}
	if len(currentRuns) > 0 {
		var incomplete *factoryv1.AgentRun
		for _, run := range currentRuns {
			if run.Status.Phase == factoryv1.RunSucceeded && incompleteRun(run) && run.Spec.FanOut == nil &&
				compiled.UnitStage != stage.Name {
				if incomplete == nil || run.CreationTimestamp.After(incomplete.CreationTimestamp.Time) ||
					(run.CreationTimestamp.Equal(&incomplete.CreationTimestamp) && run.Name > incomplete.Name) {
					incomplete = run
				}
			}
		}
		if incomplete == nil {
			// A terminal child the stage handler will process (advance, classify, fail) — not a stall.
			return ctrl.Result{}, false, nil
		}
		reason := "missing output: " + runStopReason(incomplete)
		r.recordStall(item, reason, factoryv1.FailureClassAgent, "agent-attempt")
		r.event(item, corev1.EventTypeWarning, "Stalled",
			fmt.Sprintf("%s stalled at stage %s: %s; classified agent and retrying the attempt", item.Name, stage.Name, reason))
		res, err := r.recoverRunFailure(ctx, item, compiled, stage, incomplete, nil, unitRedo{})
		return res, true, err
	}

	// No run of the current round: a running check means the stage is waiting on it (main handles).
	var checks factoryv1.CheckRunList
	if err := r.List(ctx, &checks, client.InNamespace(item.Namespace)); err != nil {
		return ctrl.Result{}, false, err
	}
	for i := range checks.Items {
		cr := &checks.Items[i]
		if cr.Spec.WorkItemRef.Name == item.Name && !factoryv1.IsSuperseded(cr.Labels) && cr.Labels[factoryv1.CheckRunStageLabel] == stage.Name {
			return ctrl.Result{}, false, nil
		}
	}
	// A missing child is derived from the typed wait state (ADR-0178 §3), never from message text: only a wait for an
	// agent/step/unit/check of this stage visit is stalled when nothing exists. A workspace, gate or publication wait
	// is handled by its own path.
	w := item.Status.Waiting
	if w == nil || w.Stage != stage.Name || w.Round != item.Status.Round {
		return ctrl.Result{}, false, nil
	}
	switch w.Kind {
	case "agent", "step", "unit", "check":
	default:
		return ctrl.Result{}, false, nil
	}
	// Confirm the child is really gone with the uncached reader: an informer lag must never spend the budget or move the
	// round while the original child is live (ADR-0178 §3).
	exists, err := r.childExists(ctx, item, stage.Name, item.Status.Round)
	if err != nil {
		return ctrl.Result{}, false, err
	}
	if exists {
		return ctrl.Result{}, false, nil
	}
	reason := fmt.Sprintf("nothing pending at stage %s (waiting for %s %s)", stage.Name, w.Kind, w.Step)
	r.recordStall(item, reason, factoryv1.FailureClassInfrastructure, "stall-restart")
	r.event(item, corev1.EventTypeWarning, "Stalled",
		fmt.Sprintf("%s stalled at stage %s: %s; classified infrastructure and recreating the child in the same round", item.Name, stage.Name, reason))
	// Handled by recreating the missing child deterministically under the same name in the same round (the stage
	// handler below creates it; the attempt and retry scope are untouched, consistent with "retry the same attempt").
	return ctrl.Result{}, false, nil
}

// childExists confirms with the uncached reader whether a live run or check of the current stage visit exists.
func (r *WorkItemReconciler) childExists(ctx context.Context, item *factoryv1.WorkItem, stage string, round int32) (bool, error) {
	reader := r.APIReader
	if reader == nil {
		reader = r.Client
	}
	roundLabel := strconv.Itoa(int(round))
	var runs factoryv1.AgentRunList
	if err := reader.List(ctx, &runs, client.InNamespace(item.Namespace)); err != nil {
		return false, err
	}
	for i := range runs.Items {
		run := &runs.Items[i]
		if run.Spec.WorkItemRef.Name != item.Name || factoryv1.IsSuperseded(run.Labels) {
			continue
		}
		if run.Spec.Stage == stage && run.Labels[factoryv1.RunRoundLabel] == roundLabel {
			return true, nil
		}
	}
	var checks factoryv1.CheckRunList
	if err := reader.List(ctx, &checks, client.InNamespace(item.Namespace)); err != nil {
		return false, err
	}
	for i := range checks.Items {
		cr := &checks.Items[i]
		if cr.Spec.WorkItemRef.Name == item.Name && !factoryv1.IsSuperseded(cr.Labels) &&
			cr.Labels[factoryv1.CheckRunStageLabel] == stage && belongsToRound(cr.Name, round) {
			return true, nil
		}
	}
	return false, nil
}

// recordStall records the newest stall on the item's recovery status (ADR-0178 §3).
func (r *WorkItemReconciler) recordStall(item *factoryv1.WorkItem, reason, class, action string) {
	rec := ensureRecovery(item)
	rec.Stall = &factoryv1.StallRecord{Reason: reason, Class: class, Action: action, At: nowPtr()}
}

// hasLiveGateFor reports whether the stage has a live Approval or Clarification — open (the item waits on a human) or
// decided/answered (the engine's own handler processes it next).
func (r *WorkItemReconciler) hasLiveGateFor(ctx context.Context, item *factoryv1.WorkItem, stage string) (bool, error) {
	var approvals factoryv1.ApprovalList
	if err := r.List(ctx, &approvals, client.InNamespace(item.Namespace)); err != nil {
		return false, err
	}
	for i := range approvals.Items {
		a := &approvals.Items[i]
		if a.Spec.WorkItemRef.Name == item.Name && a.Spec.Stage == stage && !factoryv1.IsSuperseded(a.Labels) &&
			belongsToRound(a.Name, item.Status.Round) {
			return true, nil
		}
	}
	var clarifications factoryv1.ClarificationList
	if err := r.List(ctx, &clarifications, client.InNamespace(item.Namespace)); err != nil {
		return false, err
	}
	for i := range clarifications.Items {
		c := &clarifications.Items[i]
		if c.Spec.WorkItemRef.Name == item.Name && c.Spec.Stage == stage && !factoryv1.IsSuperseded(c.Labels) &&
			belongsToRound(c.Name, item.Status.Round) {
			return true, nil
		}
	}
	return false, nil
}

// hasPendingWork reports whether anything of the item is running, queued or being delivered: a live run or check in
// Pending/Running (or with no phase yet), an undelivered outbox message, or a workspace not Ready yet.
func (r *WorkItemReconciler) hasPendingWork(ctx context.Context, item *factoryv1.WorkItem) (bool, error) {
	ns := client.InNamespace(item.Namespace)
	var runs factoryv1.AgentRunList
	if err := r.List(ctx, &runs, ns); err != nil {
		return false, err
	}
	for i := range runs.Items {
		run := &runs.Items[i]
		if run.Spec.WorkItemRef.Name != item.Name || factoryv1.IsSuperseded(run.Labels) {
			continue
		}
		if run.Status.Phase == "" || run.Status.Phase == factoryv1.RunPending || run.Status.Phase == factoryv1.RunRunning {
			return true, nil
		}
	}
	var checks factoryv1.CheckRunList
	if err := r.List(ctx, &checks, ns); err != nil {
		return false, err
	}
	for i := range checks.Items {
		cr := &checks.Items[i]
		if cr.Spec.WorkItemRef.Name != item.Name || factoryv1.IsSuperseded(cr.Labels) {
			continue
		}
		if cr.Status.Phase == "" || cr.Status.Phase == factoryv1.CheckRunPending || cr.Status.Phase == factoryv1.CheckRunRunning {
			return true, nil
		}
	}
	msgs, err := r.ownedPublications(ctx, item)
	if err != nil {
		return false, err
	}
	for i := range msgs {
		if msgs[i].Status.Phase != factoryv1.OutboxDelivered && belongsToRound(msgs[i].Name, item.Status.Round) {
			return true, nil
		}
	}
	if len(item.Spec.RepositoryRefs) > 0 {
		var workspaces factoryv1.WorkspaceList
		if err := r.List(ctx, &workspaces, ns); err != nil {
			return false, err
		}
		for i := range workspaces.Items {
			ws := &workspaces.Items[i]
			if ws.Spec.WorkItemRef.Name != item.Name || factoryv1.IsSuperseded(ws.Labels) {
				continue
			}
			if ws.Status.Phase != factoryv1.WorkspaceReady {
				return true, nil
			}
		}
	}
	return false, nil
}
