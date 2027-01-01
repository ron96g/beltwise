package controller

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/transcript"
	"github.com/ron96g/beltwise/controlplane/internal/units"
	"github.com/ron96g/beltwise/controlplane/internal/workflow"
)

// AttemptFailureType is the ArtifactType of the feedback a control-plane-classified agent stop delivers to the next
// attempt (ADR-0178 §1): what happened, the last summary and the step count.
const AttemptFailureType = "attempt-failure"

// InfraRetryLabel carries the 1-based infrastructure-retry index on a run retrying the same attempt (ADR-0178 §1).
const InfraRetryLabel = "factory.ai-dlc.io/infra-retry"

// maxRecoveryHistory bounds the recovery history kept on the item's status.
const maxRecoveryHistory = 50

// setWaiting records the typed wait state for the current stage visit (ADR-0178 §3); the stall check reads this,
// never message text.
func setWaiting(item *factoryv1.WorkItem, kind, stage, step, unit string) {
	item.Status.Waiting = &factoryv1.WaitState{Kind: kind, Stage: stage, Round: item.Status.Round, Step: step, Unit: unit}
}

// clearWaiting clears the wait state when the item moves on or acts.
func clearWaiting(item *factoryv1.WorkItem) {
	item.Status.Waiting = nil
}

func ensureRecovery(item *factoryv1.WorkItem) *factoryv1.RecoveryStatus {
	if item.Status.Recovery == nil {
		item.Status.Recovery = &factoryv1.RecoveryStatus{}
	}
	return item.Status.Recovery
}

func nowPtr() *metav1.Time {
	now := metav1.Now()
	return &now
}

// runFailureClass is a run's stop class: the controller-recorded class, else agent for an incomplete run (ADR-0178 §1).
// Empty means a legacy failure the engine treats as before C29.
func runFailureClass(run *factoryv1.AgentRun) string {
	if run.Status.FailureClass != "" {
		return run.Status.FailureClass
	}
	if incompleteRun(run) {
		return factoryv1.FailureClassAgent
	}
	return ""
}

// stageMaxAttempts is the stage's attempt bound: the loop's maxAttempts redos, else zero (one attempt only), matching
// ADR-0156's attempt counter (ADR-0178 §1).
func stageMaxAttempts(stage workflow.Stage) int {
	if stage.Loop != nil {
		return int(stage.Loop.MaxAttempts)
	}
	return 0
}

// runStopReason is why a run stopped without the result the stage needs.
func runStopReason(run *factoryv1.AgentRun) string {
	if incompleteRun(run) {
		return missingOutputMessage(run)
	}
	if run.Status.Message != "" {
		return run.Status.Message
	}
	if c := metaReadyMessage(run); c != "" {
		return c
	}
	return "failed"
}

func metaReadyMessage(run *factoryv1.AgentRun) string {
	for _, c := range run.Status.Conditions {
		if c.Type == "Ready" && c.Message != "" {
			return c.Message
		}
	}
	return ""
}

// recoveryBlockName names the smallest unit a stop belongs to, for a human-readable message.
func recoveryBlockName(run *factoryv1.AgentRun) string {
	switch {
	case run.Spec.Unit != "":
		return fmt.Sprintf("unit %s of stage %s", run.Spec.Unit, run.Spec.Stage)
	case run.Spec.Step != "" && run.Spec.Step != run.Spec.Stage:
		return fmt.Sprintf("step %s of stage %s", run.Spec.Step, run.Spec.Stage)
	default:
		return fmt.Sprintf("stage %s", run.Spec.Stage)
	}
}

// resumeAction says what a human can do to resume a stop blocked for them.
func resumeAction(run *factoryv1.AgentRun) string {
	switch {
	case run.Spec.Unit != "":
		return fmt.Sprintf("retry unit %s or restart stage %s", run.Spec.Unit, run.Spec.Stage)
	case run.Spec.Step != "" && run.Spec.Step != run.Spec.Stage:
		return fmt.Sprintf("retry step %s or restart stage %s", run.Spec.Step, run.Spec.Stage)
	default:
		return fmt.Sprintf("restart stage %s", run.Spec.Stage)
	}
}

// blockHuman blocks the item for a human with the class, the reason and the resuming action (ADR-0178 §1).
func (r *WorkItemReconciler) blockHuman(ctx context.Context, item *factoryv1.WorkItem, reason, action string) (ctrl.Result, error) {
	msg := fmt.Sprintf("blocked (class %s): %s — %s", factoryv1.FailureClassHuman, reason, action)
	clearWaiting(item)
	rec := ensureRecovery(item)
	if item.Status.Phase == phaseBlocked && item.Status.Message == msg && rec.LastStop != nil &&
		rec.LastStop.Class == factoryv1.FailureClassHuman && rec.LastStop.Reason == reason && rec.LastStop.Action == action {
		return ctrl.Result{}, nil
	}
	item.Status.Phase = phaseBlocked
	item.Status.Message = msg
	rec.LastStop = &factoryv1.RecoveryStop{Class: factoryv1.FailureClassHuman, Reason: reason, Action: action, At: nowPtr()}
	return r.updateStatus(ctx, item)
}

// historyLine renders a recovery history entry for a blocked message.
func historyLine(e factoryv1.RecoveryEntry) string {
	where := e.Stage
	if e.Unit != "" {
		where += "/" + e.Unit
	} else if e.Step != "" && e.Step != e.Stage {
		where += "/" + e.Step
	}
	if e.Attempt > 0 {
		where += fmt.Sprintf(" attempt %d", e.Attempt)
	}
	if where == "" {
		where = "item"
	}
	action := e.Action
	if action == "" {
		action = e.Class
	}
	return fmt.Sprintf("%s: %s (%s)", where, action, e.Reason)
}

func recoveryHistory(entries []factoryv1.RecoveryEntry) string {
	if len(entries) == 0 {
		return "none"
	}
	parts := make([]string, 0, len(entries))
	for _, e := range entries {
		parts = append(parts, historyLine(e))
	}
	return strings.Join(parts, "; ")
}

// consumeRecovery records one automatic recovery action against the item's budget (ADR-0178 §4). When the budget is
// used up, the item is Blocked with the history instead; ok is false and the returned result is the status write.
func (r *WorkItemReconciler) consumeRecovery(ctx context.Context, item *factoryv1.WorkItem, compiled *workflow.Compiled, entry factoryv1.RecoveryEntry) (ok bool, res ctrl.Result, err error) {
	rec := ensureRecovery(item)
	budget := compiled.RecoveryBudget
	if budget <= 0 {
		budget = workflow.DefaultRecoveryBudget
	}
	// One entry per stopped run (or deterministic stall key): a re-reconcile after a cache lag is idempotent.
	if entry.Run != "" {
		for _, h := range rec.History {
			if h.Run == entry.Run && h.Action == entry.Action {
				return true, ctrl.Result{}, nil
			}
		}
	}
	if int(rec.Used) >= budget {
		reason := fmt.Sprintf("recovery budget used up (%d/%d) before %s: %s", rec.Used, budget, entry.Action, entry.Reason)
		action := "review the history, fix the cause, then retry the unit/step or restart the stage"
		item.Status.Phase = phaseBlocked
		item.Status.Message = fmt.Sprintf("blocked (class %s): %s — %s; history: %s", factoryv1.FailureClassHuman, reason, action, recoveryHistory(rec.History))
		rec.LastStop = &factoryv1.RecoveryStop{Class: factoryv1.FailureClassHuman, Reason: reason, Action: action, At: nowPtr()}
		res, err = r.updateStatus(ctx, item)
		return false, res, err
	}
	rec.Used++
	entry.At = nowPtr()
	rec.History = append(rec.History, entry)
	if len(rec.History) > maxRecoveryHistory {
		rec.History = rec.History[len(rec.History)-maxRecoveryHistory:]
	}
	return true, ctrl.Result{}, nil
}

// infraRetries counts the infrastructure retries already made for run's logical attempt (ADR-0178 §1).
func (r *WorkItemReconciler) infraRetries(ctx context.Context, item *factoryv1.WorkItem, run *factoryv1.AgentRun) (int, error) {
	var runs factoryv1.AgentRunList
	if err := r.List(ctx, &runs, client.InNamespace(item.Namespace)); err != nil {
		return 0, err
	}
	round := run.Labels[factoryv1.RunRoundLabel]
	attempt := runAttempt(run)
	n := 0
	for i := range runs.Items {
		o := &runs.Items[i]
		if o.Spec.WorkItemRef.Name != item.Name || factoryv1.IsSuperseded(o.Labels) || o.Labels[InfraRetryLabel] == "" {
			continue
		}
		if o.Spec.Stage != run.Spec.Stage || o.Spec.Step != run.Spec.Step || o.Spec.Unit != run.Spec.Unit ||
			o.Labels[factoryv1.RunRoundLabel] != round || runAttempt(o) != attempt {
			continue
		}
		n++
	}
	return n, nil
}

// attemptsUsed counts the agent attempts already made for the same logical step/unit in the current round, excluding
// the first attempt (the redo count ADR-0156 uses; infrastructure retries share an attempt number and never count).
func (r *WorkItemReconciler) attemptsUsed(ctx context.Context, item *factoryv1.WorkItem, run *factoryv1.AgentRun) (int, error) {
	var runs factoryv1.AgentRunList
	if err := r.List(ctx, &runs, client.InNamespace(item.Namespace)); err != nil {
		return 0, err
	}
	round := strconv.Itoa(int(item.Status.Round))
	attempts := map[int]bool{}
	for i := range runs.Items {
		o := &runs.Items[i]
		if o.Spec.WorkItemRef.Name != item.Name || factoryv1.IsSuperseded(o.Labels) ||
			o.Spec.Stage != run.Spec.Stage || o.Spec.Step != run.Spec.Step || o.Spec.Unit != run.Spec.Unit ||
			o.Labels[factoryv1.RunRoundLabel] != round {
			continue
		}
		attempts[runAttempt(o)] = true
	}
	return max(len(attempts)-1, 0), nil
}

// attemptBaseNameFor is the attempt-free deterministic name of a stage's step/unit/agent run in the item's current
// round. A Unit stage's run uses the Unit id even when the stage declares its agent on a single step.
func attemptBaseNameFor(item *factoryv1.WorkItem, stage workflow.Stage, stageName, step, unit, round string) string {
	if unit != "" {
		return fmt.Sprintf("%s-%s-%s-r%s", item.Name, stageName, dnsName(unit), round)
	}
	if len(stage.Steps) > 0 {
		return fmt.Sprintf("%s-%s-%s-r%s", item.Name, stageName, dnsName(step), round)
	}
	return fmt.Sprintf("%s-%s-r%s", item.Name, stageName, round)
}

// attemptBaseName is the attempt-free deterministic name of the run's logical step/unit/agent attempt.
func attemptBaseName(item *factoryv1.WorkItem, stage workflow.Stage, run *factoryv1.AgentRun) string {
	round := run.Labels[factoryv1.RunRoundLabel]
	if round == "" {
		round = strconv.Itoa(int(item.Status.Round))
	}
	return attemptBaseNameFor(item, stage, run.Spec.Stage, run.Spec.Step, run.Spec.Unit, round)
}

// currentRunFor is the newest live run of a stage's logical step/unit in the item's current round, or nil. A later
// infrastructure retry of the same attempt (same attempt number, newer creation) wins a tie (ADR-0178 §1).
func (r *WorkItemReconciler) currentRunFor(ctx context.Context, item *factoryv1.WorkItem, stage, step, unit string) (*factoryv1.AgentRun, error) {
	var runs factoryv1.AgentRunList
	if err := r.List(ctx, &runs, client.InNamespace(item.Namespace)); err != nil {
		return nil, err
	}
	round := strconv.Itoa(int(item.Status.Round))
	var cur *factoryv1.AgentRun
	for i := range runs.Items {
		run := &runs.Items[i]
		if run.Spec.WorkItemRef.Name != item.Name || factoryv1.IsSuperseded(run.Labels) ||
			run.Spec.Stage != stage || run.Spec.Step != step || run.Spec.Unit != unit ||
			run.Labels[factoryv1.RunRoundLabel] != round {
			continue
		}
		if cur == nil || runAttempt(run) > runAttempt(cur) ||
			(runAttempt(run) == runAttempt(cur) && (run.CreationTimestamp.Time.After(cur.CreationTimestamp.Time) ||
				(run.CreationTimestamp.Equal(&cur.CreationTimestamp) && run.Name > cur.Name))) {
			cur = run
		}
	}
	return cur, nil
}

// attemptRunName is the deterministic name of a logical attempt's run: its base, the attempt suffix (when > 1) and
// the infrastructure-retry suffix (when retrying the same attempt, ADR-0178 §1).
func attemptRunName(item *factoryv1.WorkItem, stage workflow.Stage, run *factoryv1.AgentRun, attempt, infra int) string {
	name := attemptBaseName(item, stage, run) + attemptSuffix(attempt)
	if infra > 0 {
		name += fmt.Sprintf("-i%d", infra)
	}
	return name
}

// createRetryRun clones a stopped run as the next attempt (agent) or an infrastructure retry of the same attempt. The
// attempt gets the attempt-failure input (agent only); an infrastructure retry keeps the attempt's exact job.
func (r *WorkItemReconciler) createRetryRun(ctx context.Context, item *factoryv1.WorkItem, stage workflow.Stage, failed *factoryv1.AgentRun, attempt, infra int, failureInput string) (*factoryv1.AgentRun, error) {
	spec := *failed.Spec.DeepCopy()
	if failureInput != "" {
		if !contains(spec.Inputs, failureInput) {
			spec.Inputs = append(spec.Inputs, failureInput)
		}
		spec.Task += fmt.Sprintf("\nThis is attempt %d: the previous attempt stopped (%s). Read the %s input for what happened, fix the cause, then complete the work.",
			attempt, runStopReason(failed), failureInput)
	}
	labels := runLabels(item)
	if attempt > 1 {
		labels[factoryv1.RunAttemptLabel] = strconv.Itoa(attempt)
	} else if failed.Labels[factoryv1.RunAttemptLabel] != "" {
		labels[factoryv1.RunAttemptLabel] = failed.Labels[factoryv1.RunAttemptLabel]
	}
	if infra > 0 {
		labels[InfraRetryLabel] = strconv.Itoa(infra)
	}
	run := factoryv1.AgentRun{
		ObjectMeta: metav1.ObjectMeta{
			Name:            attemptRunName(item, stage, failed, attempt, infra),
			Namespace:       item.Namespace,
			Labels:          labels,
			OwnerReferences: []metav1.OwnerReference{ownerRef(item)},
		},
		Spec: spec,
	}
	if err := r.Create(ctx, &run); err != nil && !apierrors.IsAlreadyExists(err) {
		return nil, err
	}
	return &run, nil
}

// attemptFailure is the attempt-failure input's shape (the ArtifactType's schema).
type attemptFailure struct {
	Run          string `json:"run"`
	Stage        string `json:"stage"`
	Step         string `json:"step,omitempty"`
	Unit         string `json:"unit,omitempty"`
	Attempt      int    `json:"attempt"`
	FailureClass string `json:"failureClass"`
	Reason       string `json:"reason"`
	LastSummary  string `json:"lastSummary,omitempty"`
	StepCount    int    `json:"stepCount"`
}

// ensureAttemptFailure records what happened to a stopped attempt as an attempt-failure artifact owned by the item,
// produced by the failed run (deterministic name, written once; ADR-0178 §1).
func (r *WorkItemReconciler) ensureAttemptFailure(ctx context.Context, item *factoryv1.WorkItem, run *factoryv1.AgentRun) error {
	name := run.Name + "-" + AttemptFailureType
	var existing factoryv1.Artifact
	if err := r.Get(ctx, types.NamespacedName{Namespace: item.Namespace, Name: name}, &existing); err == nil {
		return nil
	} else if !apierrors.IsNotFound(err) {
		return err
	}
	body := attemptFailure{
		Run: run.Name, Stage: run.Spec.Stage, Step: run.Spec.Step, Unit: run.Spec.Unit,
		Attempt: runAttempt(run), FailureClass: runFailureClass(run), Reason: runStopReason(run),
		StepCount: r.runStepCount(ctx, run.Name),
	}
	if run.Status.Result != nil {
		body.LastSummary = run.Status.Result.Summary
	}
	if body.Reason == "" {
		body.Reason = "the attempt stopped without delivering its result"
	}
	content, err := json.MarshalIndent(body, "", "  ")
	if err != nil {
		return err
	}
	a := factoryv1.Artifact{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: item.Namespace, Labels: runLabels(item), OwnerReferences: []metav1.OwnerReference{ownerRef(item)}},
		Spec: factoryv1.ArtifactSpec{
			WorkItemRef:     factoryv1.LocalRef{Name: item.Name, Namespace: item.Namespace},
			Stage:           run.Spec.Stage,
			ArtifactTypeRef: factoryv1.LocalRef{Name: AttemptFailureType, Namespace: item.Namespace},
			Content:         string(content),
			ProducedBy:      &factoryv1.LocalRef{Name: run.Name, Namespace: item.Namespace},
		},
	}
	if err := r.Create(ctx, &a); err != nil && !apierrors.IsAlreadyExists(err) {
		return err
	}
	return nil
}

// runStepCount is the run's observed model-step count (the observed transcript's model entries), 0 when unavailable.
func (r *WorkItemReconciler) runStepCount(ctx context.Context, run string) int {
	if r.CheckLogs == nil {
		return 0
	}
	entries, err := r.CheckLogs.Entries(ctx, run)
	if err != nil {
		return 0
	}
	n := 0
	for _, e := range entries {
		if e.Source == transcript.Observed && e.Role == "model" {
			n++
		}
	}
	return n
}

// recoverRunFailure classifies a stopped run and takes the ADR-0178 response: infrastructure retries the same attempt
// (bounded by maxInfraRetries, no agent attempt used); agent creates the next attempt with an attempt-failure input
// (bounded by the stage's attempts); a used-up bound blocks the item for a human with the class, reason and action.
func (r *WorkItemReconciler) recoverRunFailure(ctx context.Context, item *factoryv1.WorkItem, compiled *workflow.Compiled, stage workflow.Stage, run *factoryv1.AgentRun, ready []factoryv1.Workspace, redo unitRedo) (ctrl.Result, error) {
	class := runFailureClass(run)
	if class == factoryv1.FailureClassInfrastructure {
		used, err := r.infraRetries(ctx, item, run)
		if err != nil {
			return ctrl.Result{}, err
		}
		if used >= compiled.MaxInfraRetries {
			return r.blockHuman(ctx, item,
				fmt.Sprintf("%s: infrastructure retries used up (%d/%d): %s", recoveryBlockName(run), used, compiled.MaxInfraRetries, runStopReason(run)),
				"fix the environment, then "+resumeAction(run))
		}
		ok, res, err := r.consumeRecovery(ctx, item, compiled, factoryv1.RecoveryEntry{
			Run: run.Name, Stage: run.Spec.Stage, Step: run.Spec.Step, Unit: run.Spec.Unit, Attempt: int32(runAttempt(run)),
			Class: factoryv1.FailureClassInfrastructure, Reason: runStopReason(run), Action: "infrastructure-retry",
		})
		if err != nil || !ok {
			return res, err
		}
		if _, err := r.createRetryRun(ctx, item, stage, run, runAttempt(run), used+1, ""); err != nil {
			return ctrl.Result{}, err
		}
		item.Status.Phase = phaseRunning
		item.Status.Message = fmt.Sprintf("%s attempt %d: retrying after an infrastructure failure (%d/%d) · %s",
			recoveryBlockName(run), runAttempt(run), used+1, compiled.MaxInfraRetries, runStopReason(run))
		return r.updateStatus(ctx, item)
	}
	// Agent (or a class the engine does not retry): the next attempt of the same Unit/step, bounded by the stage's
	// attempts, with the attempt-failure input.
	if class == factoryv1.FailureClassHuman {
		return r.blockHuman(ctx, item, fmt.Sprintf("%s: %s", recoveryBlockName(run), runStopReason(run)), resumeAction(run))
	}
	used, err := r.attemptsUsed(ctx, item, run)
	if err != nil {
		return ctrl.Result{}, err
	}
	maxAttempts := stageMaxAttempts(stage)
	if used >= maxAttempts {
		return r.blockHuman(ctx, item,
			fmt.Sprintf("%s: attempts used up after attempt %d: %s", recoveryBlockName(run), runAttempt(run), runStopReason(run)),
			resumeAction(run))
	}
	if err := r.ensureAttemptFailure(ctx, item, run); err != nil {
		return ctrl.Result{}, err
	}
	ok, res, err := r.consumeRecovery(ctx, item, compiled, factoryv1.RecoveryEntry{
		Run: run.Name, Stage: run.Spec.Stage, Step: run.Spec.Step, Unit: run.Spec.Unit, Attempt: int32(runAttempt(run) + 1),
		Class: factoryv1.FailureClassAgent, Reason: runStopReason(run), Action: "agent-attempt",
	})
	if err != nil || !ok {
		return res, err
	}
	if run.Spec.Unit != "" && compiled.UnitStage == run.Spec.Stage {
		// A Unit attempt is built from its manifest obligations, so the next attempt keeps that task and adds the
		// attempt-failure input.
		u, err := r.unitByID(ctx, item, compiled, stage, run.Spec.Unit)
		if err != nil {
			return ctrl.Result{}, err
		}
		attempt := runAttempt(run) + 1
		if err := r.createUnitRun(ctx, item, compiled, stage, u, ready, attempt, redo, AttemptFailureType); err != nil {
			return ctrl.Result{}, err
		}
		item.Status.Phase = phaseRunning
		item.Status.Message = fmt.Sprintf("unit %s attempt %d/%d · %s", u.ID, attempt, maxAttempts+1, runStopReason(run))
		return r.updateStatus(ctx, item)
	}
	attempt := runAttempt(run) + 1
	if run.Status.Phase == factoryv1.RunSucceeded && incompleteRun(run) {
		recordRunExport(item, run)
	}
	if _, err := r.createRetryRun(ctx, item, stage, run, attempt, 0, AttemptFailureType); err != nil {
		return ctrl.Result{}, err
	}
	item.Status.Phase = phaseRunning
	item.Status.Message = fmt.Sprintf("%s attempt %d/%d · %s", recoveryBlockName(run), attempt, maxAttempts+1, runStopReason(run))
	return r.updateStatus(ctx, item)
}

// unitByID resolves a Unit from the item's manifest (for re-building a Unit attempt).
func (r *WorkItemReconciler) unitByID(ctx context.Context, item *factoryv1.WorkItem, compiled *workflow.Compiled, stage workflow.Stage, id string) (units.Unit, error) {
	content, err := r.unitManifest(ctx, item, compiled.UnitManifest)
	if err != nil {
		return units.Unit{}, err
	}
	allowed, err := r.unitAllowlist(ctx, item)
	if err != nil {
		return units.Unit{}, err
	}
	m, err := units.ParseUnitManifest(content, nil, allowed)
	if err != nil {
		return units.Unit{}, err
	}
	for _, u := range m.Units {
		if u.ID == id {
			return u, nil
		}
	}
	return units.Unit{}, fmt.Errorf("unit %q is not in the %s manifest", id, compiled.UnitManifest)
}
