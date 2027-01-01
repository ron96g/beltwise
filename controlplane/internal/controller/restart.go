package controller

import (
	"context"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/workflow"
)

// restartPending reports whether the item carries a restart request the engine has not handled yet (ADR-0133). The
// request is spec (a human's input, rule 5); the handled id is status, so each restart is handled exactly once.
func restartPending(item *factoryv1.WorkItem) bool {
	return item.Spec.Restart != nil && item.Spec.Restart.ID != "" && item.Spec.Restart.ID != item.Status.RestartHandled
}

// restart handles the item's pending restart (ADR-0133): it labels the children of the restarted and later stages
// superseded (history is kept, never deleted), then re-enters the target stage with a fresh round. Every step is
// idempotent — a label already set is left alone and the status write records the handled id — so a reconcile that
// fails half-way converges on the next one. An unknown stage is a Warning event and is handled without any change.
func (r *WorkItemReconciler) restart(ctx context.Context, item *factoryv1.WorkItem) (ctrl.Result, error) {
	req := item.Spec.Restart
	// A workflow that cannot be loaded or compiled now may be fixed later: the request stays pending and the reconcile
	// is retried, so the restart id is not consumed by a transient error. Only an unknown stage is handled as ignored.
	compiled, err := r.compile(ctx, item)
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("restart %s: %w", req.ID, err)
	}
	target := req.Stage
	if target == "" {
		target = compiled.First()
	}
	affected := stagesFrom(compiled, target)
	if affected == nil {
		r.event(item, corev1.EventTypeWarning, "RestartIgnored", fmt.Sprintf("unknown stage %q", req.Stage))
		item.Status.RestartHandled = req.ID
		return r.updateStatus(ctx, item)
	}
	// A step restart (ADR-0138) keeps the stage's earlier steps: their live runs and artifacts are not superseded and
	// the stage visit starts at the step. The first step (or a stage with at most one step) is a plain stage restart.
	keep, startStep, ok := keptSteps(compiled, target, req.Step)
	if !ok {
		r.event(item, corev1.EventTypeWarning, "RestartIgnored", fmt.Sprintf("unknown step %q of stage %q", req.Step, target))
		item.Status.RestartHandled = req.ID
		return r.updateStatus(ctx, item)
	}
	if err := r.supersede(ctx, item, restartScope{affected: affected, stage: target, keep: keep}, req.ID); err != nil {
		return ctrl.Result{}, err
	}
	candidate, err := r.currentCandidate(ctx, item)
	if err != nil {
		return ctrl.Result{}, err
	}
	item.Status.RestartHandled = req.ID
	item.Status.CandidateCommit = candidate
	item.Status.LastCheck = nil
	from := "stage " + target
	if startStep != "" {
		from += " step " + startStep
	}
	if req.Reason != "" {
		from += ": " + req.Reason
	}
	r.event(item, corev1.EventTypeNormal, "Restarted", "from "+from)
	item.Status.Stage = target
	item.Status.Round++
	item.Status.Phase = phaseRunning
	item.Status.LastOutcome = ""
	item.Status.Message = req.Reason
	item.Status.StartStep = startStep
	item.Status.UnitRetry = nil
	item.Status.UnitRedo = nil
	clearWaiting(item)
	// A human restart is an explicit intervention: the recovery budget starts fresh (ADR-0178 §4).
	resetRecovery(item)
	return r.updateStatus(ctx, item)
}

// keptSteps resolves a step restart: the earlier steps of the stage to keep and the step the visit starts at. An empty
// step, the first step, or a stage with at most one step is a plain stage restart (nothing kept). ok is false for a
// step the stage does not declare.
func keptSteps(compiled *workflow.Compiled, stage, step string) (keep map[string]bool, start string, ok bool) {
	if step == "" {
		return nil, "", true
	}
	st, _ := compiled.Get(stage)
	if len(st.Steps) == 0 {
		return nil, "", step == stage
	}
	for i, s := range st.Steps {
		if s.Name != step {
			continue
		}
		if i == 0 {
			return nil, "", true
		}
		keep = map[string]bool{}
		for _, earlier := range st.Steps[:i] {
			keep[earlier.Name] = true
		}
		return keep, step, true
	}
	return nil, "", false
}

// restartScope is what a restart supersedes: every child of the affected stages, except — for a step restart — the
// runs and artifacts of the target stage's kept (earlier) steps.
type restartScope struct {
	affected map[string]bool
	stage    string
	keep     map[string]bool
}

func (s restartScope) covers(stage, step string) bool {
	return s.affected[stage] && !(stage == s.stage && s.keep[step])
}

// stagesFrom is the set of the target stage and every stage declared after it, or nil when the target is unknown.
func stagesFrom(compiled *workflow.Compiled, target string) map[string]bool {
	for i, s := range compiled.Stages {
		if s.Name != target {
			continue
		}
		out := map[string]bool{}
		for _, later := range compiled.Stages[i:] {
			out[later.Name] = true
		}
		return out
	}
	return nil
}

// childScope is what a restart or retry supersedes: the runs, artifacts and checks matching the predicates, and the
// open gates (approvals, clarifications) and failed publications of the affected stages (ADR-0178 §2).
type childScope struct {
	run    func(*factoryv1.AgentRun) bool
	check  func(*factoryv1.CheckRun) bool
	stages map[string]bool
}

// supersede labels the children of a restart's affected stages, and its open gates, superseded (ADR-0133).
func (r *WorkItemReconciler) supersede(ctx context.Context, item *factoryv1.WorkItem, scope restartScope, id string) error {
	return r.supersedeWith(ctx, item, id, childScope{
		run: func(o *factoryv1.AgentRun) bool {
			return o.Spec.WorkItemRef.Name == item.Name && scope.covers(o.Spec.Stage, o.Spec.Step)
		},
		check: func(o *factoryv1.CheckRun) bool {
			return o.Spec.WorkItemRef.Name == item.Name && scope.affected[o.Labels[factoryv1.CheckRunStageLabel]]
		},
		stages: scope.affected,
	})
}

// supersedeWith is the one supersede implementation shared by restart and Retry (rule 20): it labels matching live runs,
// the artifacts they produced, matching checks, the open approvals/clarifications of the affected stages and failed
// publications with the request id. History is kept; already superseded objects keep their original id.
func (r *WorkItemReconciler) supersedeWith(ctx context.Context, item *factoryv1.WorkItem, id string, scope childScope) error {
	ns := client.InNamespace(item.Namespace)
	var runs factoryv1.AgentRunList
	if err := r.List(ctx, &runs, ns); err != nil {
		return err
	}
	runNames := map[string]bool{}
	for i := range runs.Items {
		o := &runs.Items[i]
		if scope.run != nil && scope.run(o) {
			runNames[o.Name] = true
			if err := r.markSuperseded(ctx, o, id); err != nil {
				return err
			}
		}
	}
	var artifacts factoryv1.ArtifactList
	if err := r.List(ctx, &artifacts, ns); err != nil {
		return err
	}
	for i := range artifacts.Items {
		o := &artifacts.Items[i]
		if o.Spec.WorkItemRef.Name == item.Name && o.Spec.ProducedBy != nil && runNames[o.Spec.ProducedBy.Name] {
			if err := r.markSuperseded(ctx, o, id); err != nil {
				return err
			}
		}
	}
	var checks factoryv1.CheckRunList
	if err := r.List(ctx, &checks, ns); err != nil {
		return err
	}
	for i := range checks.Items {
		o := &checks.Items[i]
		if scope.check != nil && scope.check(o) {
			if err := r.markSuperseded(ctx, o, id); err != nil {
				return err
			}
		}
	}
	var approvals factoryv1.ApprovalList
	if err := r.List(ctx, &approvals, ns); err != nil {
		return err
	}
	for i := range approvals.Items {
		o := &approvals.Items[i]
		if o.Spec.WorkItemRef.Name == item.Name && scope.stages[o.Spec.Stage] && o.Spec.Decision == "" {
			if err := r.markSuperseded(ctx, o, id); err != nil {
				return err
			}
		}
	}
	var clarifications factoryv1.ClarificationList
	if err := r.List(ctx, &clarifications, ns); err != nil {
		return err
	}
	for i := range clarifications.Items {
		o := &clarifications.Items[i]
		if o.Spec.WorkItemRef.Name == item.Name && scope.stages[o.Spec.Stage] && o.Status.Phase != "Answered" {
			if err := r.markSuperseded(ctx, o, id); err != nil {
				return err
			}
		}
	}
	// A failed publication is acknowledged by the restart/retry (ADR-0161 §7): it no longer blocks the item, and the
	// fresh round publishes again under a new key.
	msgs, err := r.ownedPublications(ctx, item)
	if err != nil {
		return err
	}
	for i := range msgs {
		if msgs[i].Status.Phase == factoryv1.OutboxFailed {
			if err := r.markSuperseded(ctx, &msgs[i], id); err != nil {
				return err
			}
		}
	}
	return nil
}

// markSuperseded sets the restart label with a merge patch (labels only; the object's spec and status are untouched).
// An object already superseded keeps its original restart id.
func (r *WorkItemReconciler) markSuperseded(ctx context.Context, obj client.Object, id string) error {
	if obj.GetLabels()[factoryv1.RestartSupersededLabel] != "" {
		return nil
	}
	base := obj.DeepCopyObject().(client.Object)
	labels := obj.GetLabels()
	if labels == nil {
		labels = map[string]string{}
	}
	labels[factoryv1.RestartSupersededLabel] = id
	obj.SetLabels(labels)
	return r.Patch(ctx, obj, client.MergeFrom(base))
}

// currentCandidate is the newest export of the item's non-superseded runs: after a restart, a later run starts from
// the code the surviving (earlier) stages produced, never from a superseded run's (ADR-0127). Empty means the base.
func (r *WorkItemReconciler) currentCandidate(ctx context.Context, item *factoryv1.WorkItem) (string, error) {
	var runs factoryv1.AgentRunList
	if err := r.List(ctx, &runs, client.InNamespace(item.Namespace)); err != nil {
		return "", err
	}
	var newest *factoryv1.AgentRun
	for i := range runs.Items {
		run := &runs.Items[i]
		if run.Spec.WorkItemRef.Name != item.Name || run.Status.ExportRef == "" || factoryv1.IsSuperseded(run.Labels) {
			continue
		}
		if newest == nil || run.CreationTimestamp.After(newest.CreationTimestamp.Time) ||
			(run.CreationTimestamp.Equal(&newest.CreationTimestamp) && run.Name > newest.Name) {
			newest = run
		}
	}
	if newest == nil {
		return "", nil
	}
	return newest.Status.ExportRef, nil
}

// event records a Kubernetes Event on the item when a recorder is wired.
func (r *WorkItemReconciler) event(item *factoryv1.WorkItem, kind, reason, message string) {
	if r.Events != nil {
		r.Events.Event(item, kind, reason, message)
	}
}
