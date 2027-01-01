package controller

import (
	"context"
	"fmt"
	"strings"

	corev1 "k8s.io/api/core/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/units"
	"github.com/ron96g/beltwise/controlplane/internal/workflow"
)

// retryPending reports whether the item carries a retry request the engine has not handled yet (ADR-0178 §2).
func retryPending(item *factoryv1.WorkItem) bool {
	return item.Spec.Retry != nil && item.Spec.Retry.ID != "" && item.Spec.Retry.ID != item.Status.RetryHandled
}

// resetRecovery resets the item's recovery budget and history after an explicit human restart or retry (ADR-0178 §4).
func resetRecovery(item *factoryv1.WorkItem) {
	item.Status.Recovery = nil
}

// handleRetry handles a human's Retry request for one Unit (and its downstream Units) or one failed step (ADR-0178 §2).
// It supersedes only the smallest affected children, starts the work again from the appropriate commit and handles
// each id exactly once (status.retryHandled); an unknown target is a Warning and is handled without other changes.
func (r *WorkItemReconciler) handleRetry(ctx context.Context, item *factoryv1.WorkItem) (ctrl.Result, error) {
	req := item.Spec.Retry
	compiled, err := r.compile(ctx, item)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("retry %s: %w", req.ID, err)
	}
	switch item.Status.Phase {
	case phaseAwaitingApproval, phaseDone, phaseClosed:
		r.event(item, corev1.EventTypeWarning, "RetryIgnored", fmt.Sprintf("cannot retry while the item is %s", item.Status.Phase))
		item.Status.RetryHandled = req.ID
		return r.updateStatus(ctx, item)
	}
	if item.Status.Stage == "" {
		r.event(item, corev1.EventTypeWarning, "RetryIgnored", "the item has no current stage")
		item.Status.RetryHandled = req.ID
		return r.updateStatus(ctx, item)
	}
	stage, ok := compiled.Get(item.Status.Stage)
	if !ok {
		r.event(item, corev1.EventTypeWarning, "RetryIgnored", fmt.Sprintf("current stage %q is not in the workflow", item.Status.Stage))
		item.Status.RetryHandled = req.ID
		return r.updateStatus(ctx, item)
	}
	if req.Unit != "" {
		return r.retryUnitRequest(ctx, item, compiled, stage, req)
	}
	return r.retryStepRequest(ctx, item, stage, req)
}

// retryUnitRequest retries one Unit and its downstream Units in the dependency graph (ADR-0178 §2).
func (r *WorkItemReconciler) retryUnitRequest(ctx context.Context, item *factoryv1.WorkItem, compiled *workflow.Compiled, stage workflow.Stage, req *factoryv1.RetryRequest) (ctrl.Result, error) {
	if compiled.UnitStage != stage.Name {
		r.event(item, corev1.EventTypeWarning, "RetryIgnored", fmt.Sprintf("stage %q is not a Unit stage", stage.Name))
		item.Status.RetryHandled = req.ID
		return r.updateStatus(ctx, item)
	}
	content, err := r.unitManifest(ctx, item, compiled.UnitManifest)
	if err != nil {
		return ctrl.Result{}, err
	}
	allowed, err := r.unitAllowlist(ctx, item)
	if err != nil {
		return ctrl.Result{}, err
	}
	manifest, err := units.ParseUnitManifest(content, nil, allowed)
	if err != nil {
		r.event(item, corev1.EventTypeWarning, "RetryIgnored", fmt.Sprintf("the units manifest is invalid: %v", err))
		item.Status.RetryHandled = req.ID
		return r.updateStatus(ctx, item)
	}
	found := false
	for _, u := range manifest.Units {
		if u.ID == req.Unit {
			found = true
			break
		}
	}
	if !found {
		r.event(item, corev1.EventTypeWarning, "RetryIgnored", fmt.Sprintf("unknown unit %q", req.Unit))
		item.Status.RetryHandled = req.ID
		return r.updateStatus(ctx, item)
	}
	// Refuse retrying a Unit that is already ready: its commit and any later independent Unit's work would be dropped
	// while those Units stayed ready (ADR-0178 §2). Judge readiness in the active redo scope when there is one.
	active := unitRedo{}
	if ur := item.Status.UnitRedo; ur != nil && ur.Stage == stage.Name && ur.Round == item.Status.Round {
		active = unitRedo{Units: stringSet(ur.Units), ReportType: ur.ReportType}
	}
	ledger, err := r.unitLedger(ctx, item, stage.Name, compiled.UnitResult, manifest, active)
	if err != nil {
		return ctrl.Result{}, err
	}
	if p, ok := ledger[req.Unit]; ok && p.Ready {
		msg := fmt.Sprintf("retry ignored: unit %s is already ready", req.Unit)
		r.event(item, corev1.EventTypeWarning, "RetryIgnored", msg)
		item.Status.RetryHandled = req.ID
		item.Status.Message = msg
		return r.updateStatus(ctx, item)
	}
	redo := unitDownstream(manifest, req.Unit)

	// The commit the target Unit's last attempt started from becomes the base of the retried work (ADR-0178 §2).
	base := item.Status.CandidateCommit
	var runs factoryv1.AgentRunList
	if err := r.List(ctx, &runs, client.InNamespace(item.Namespace)); err != nil {
		return ctrl.Result{}, err
	}
	var target *factoryv1.AgentRun
	for i := range runs.Items {
		run := &runs.Items[i]
		if run.Spec.WorkItemRef.Name != item.Name || run.Spec.Stage != stage.Name || run.Spec.Unit != req.Unit || factoryv1.IsSuperseded(run.Labels) {
			continue
		}
		if target == nil || run.CreationTimestamp.After(target.CreationTimestamp.Time) ||
			(run.CreationTimestamp.Equal(&target.CreationTimestamp) && runAttempt(run) > runAttempt(target)) {
			target = run
		}
	}
	if target != nil && target.Status.BaseCommit != "" {
		base = target.Status.BaseCommit
	}

	affected := func(run *factoryv1.AgentRun) bool {
		return run.Spec.WorkItemRef.Name == item.Name && run.Spec.Stage == stage.Name && run.Spec.Unit != "" && redo[run.Spec.Unit]
	}
	if err := r.supersedeWith(ctx, item, req.ID, childScope{
		run: affected,
		check: func(cr *factoryv1.CheckRun) bool {
			if cr.Spec.WorkItemRef.Name != item.Name || cr.Labels[factoryv1.CheckRunStageLabel] != stage.Name {
				return false
			}
			return redo[checkUnitOf(cr.Name, item.Name, stage.Name, manifest)]
		},
		stages: map[string]bool{stage.Name: true},
	}); err != nil {
		return ctrl.Result{}, err
	}
	item.Status.RetryHandled = req.ID
	item.Status.CandidateCommit = base
	item.Status.LastCheck = nil
	item.Status.Stage = stage.Name
	item.Status.Round++
	item.Status.Phase = phaseRunning
	item.Status.LastOutcome = ""
	item.Status.StartStep = ""
	item.Status.Message = fmt.Sprintf("retrying unit %s", req.Unit)
	item.Status.UnitRetry = &factoryv1.UnitRetryStatus{Round: item.Status.Round}
	trimUnitRedo(item, stage.Name, manifest, ledger, redo, item.Status.Round)
	clearWaiting(item)
	resetRecovery(item)
	r.event(item, corev1.EventTypeNormal, "Retried", fmt.Sprintf("unit %s (and its downstream Units)", req.Unit))
	return r.updateStatus(ctx, item)
}

// trimUnitRedo moves a persisted review redo set to the retry's new round, dropping Units outside the retried closure
// that are already ready: they must not be re-run just because the round moved (ADR-0178 §2).
func trimUnitRedo(item *factoryv1.WorkItem, stage string, manifest units.Manifest, ledger map[string]unitProgress, retried map[string]bool, newRound int32) {
	ur := item.Status.UnitRedo
	if ur == nil || ur.Stage != stage {
		return
	}
	inSet := stringSet(ur.Units)
	kept := []string{}
	for _, u := range manifest.Units {
		if retried[u.ID] {
			kept = append(kept, u.ID)
			continue
		}
		if !inSet[u.ID] {
			continue
		}
		if p, ok := ledger[u.ID]; ok && p.Ready {
			continue
		}
		kept = append(kept, u.ID)
	}
	ur.Units = kept
	ur.Round = newRound
}

// checkUnitOf resolves the Unit id a readiness CheckRun belongs to by exact (longest) name segment, never prefix-only
// (unit `api` must not claim a check of unit `api-tests`).
func checkUnitOf(checkName, itemName, stageName string, manifest units.Manifest) string {
	prefix := itemName + "-" + stageName + "-"
	rest, ok := strings.CutPrefix(checkName, prefix)
	if !ok {
		return ""
	}
	best := ""
	for _, u := range manifest.Units {
		seg := dnsName(u.ID) + "-"
		if strings.HasPrefix(rest, seg) && len(seg) > len(best) {
			best = u.ID
		}
	}
	return best
}

// retryStepRequest retries only the named step of the current stage; earlier steps keep their live results (ADR-0178 §2).
func (r *WorkItemReconciler) retryStepRequest(ctx context.Context, item *factoryv1.WorkItem, stage workflow.Stage, req *factoryv1.RetryRequest) (ctrl.Result, error) {
	targetIdx := -1
	if len(stage.Steps) == 0 {
		if req.Step != stage.Name {
			r.event(item, corev1.EventTypeWarning, "RetryIgnored", fmt.Sprintf("stage %q has no step %q", stage.Name, req.Step))
			item.Status.RetryHandled = req.ID
			return r.updateStatus(ctx, item)
		}
	} else {
		for i, s := range stage.Steps {
			if s.Name == req.Step {
				targetIdx = i
				break
			}
		}
		if targetIdx < 0 {
			r.event(item, corev1.EventTypeWarning, "RetryIgnored", fmt.Sprintf("unknown step %q of stage %q", req.Step, stage.Name))
			item.Status.RetryHandled = req.ID
			return r.updateStatus(ctx, item)
		}
	}
	base := item.Status.CandidateCommit
	if targetIdx >= 0 {
		prior, err := r.latestLiveStepRun(ctx, item, stage.Name, stage.Steps[targetIdx].Name)
		if err != nil {
			return ctrl.Result{}, err
		}
		if prior != nil && prior.Status.BaseCommit != "" {
			base = prior.Status.BaseCommit
		}
	} else {
		prior, err := r.currentRunFor(ctx, item, stage.Name, stage.Name, "")
		if err != nil {
			return ctrl.Result{}, err
		}
		if prior != nil && prior.Status.BaseCommit != "" {
			base = prior.Status.BaseCommit
		}
	}
	affected := func(run *factoryv1.AgentRun) bool {
		if run.Spec.WorkItemRef.Name != item.Name || run.Spec.Stage != stage.Name {
			return false
		}
		if len(stage.Steps) == 0 {
			return true
		}
		// The target step and the later steps are superseded; earlier steps keep their live runs and artifacts.
		for i, s := range stage.Steps {
			if s.Name == run.Spec.Step {
				return i >= targetIdx
			}
		}
		return false
	}
	if err := r.supersedeWith(ctx, item, req.ID, childScope{
		run: affected,
		check: func(cr *factoryv1.CheckRun) bool {
			return cr.Spec.WorkItemRef.Name == item.Name && cr.Labels[factoryv1.CheckRunStageLabel] == stage.Name
		},
		stages: map[string]bool{stage.Name: true},
	}); err != nil {
		return ctrl.Result{}, err
	}
	item.Status.RetryHandled = req.ID
	item.Status.CandidateCommit = base
	item.Status.LastCheck = nil
	item.Status.Stage = stage.Name
	item.Status.Round++
	item.Status.Phase = phaseRunning
	item.Status.LastOutcome = ""
	if len(stage.Steps) > 0 {
		item.Status.StartStep = req.Step
	} else {
		item.Status.StartStep = ""
	}
	item.Status.Message = fmt.Sprintf("retrying step %s", req.Step)
	clearWaiting(item)
	resetRecovery(item)
	r.event(item, corev1.EventTypeNormal, "Retried", fmt.Sprintf("step %s of stage %s", req.Step, stage.Name))
	return r.updateStatus(ctx, item)
}

// unitDownstream is the target Unit and every Unit downstream of it in the dependency graph.
func unitDownstream(m units.Manifest, root string) map[string]bool {
	return unitClosure(m, []string{root})
}

// unitClosure is the roots plus every Unit downstream of them in the dependency graph.
func unitClosure(m units.Manifest, roots []string) map[string]bool {
	out := map[string]bool{}
	for _, r := range roots {
		out[r] = true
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
