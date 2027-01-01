package controller

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/checkfail"
	"github.com/ron96g/beltwise/controlplane/internal/transcript"
	"github.com/ron96g/beltwise/controlplane/internal/units"
	"github.com/ron96g/beltwise/controlplane/internal/workflow"
)

// CheckFailuresType is the ArtifactType of the feedback a `check: failed` loop delivers to the re-attempt (ADR-0156).
const CheckFailuresType = "check-failures"

// runAttempt is a Unit run's attempt number (1 when unlabelled, e.g. a run created before ADR-0156).
func runAttempt(run *factoryv1.AgentRun) int {
	if n, err := strconv.Atoi(run.Labels[factoryv1.RunAttemptLabel]); err == nil && n > 0 {
		return n
	}
	return 1
}

// currentUnitRun is the Unit's newest live attempt in the item's current round, or nil.
func (r *WorkItemReconciler) currentUnitRun(ctx context.Context, item *factoryv1.WorkItem, stage, unit string) (*factoryv1.AgentRun, error) {
	var runs factoryv1.AgentRunList
	if err := r.List(ctx, &runs, client.InNamespace(item.Namespace)); err != nil {
		return nil, err
	}
	round := strconv.Itoa(int(item.Status.Round))
	var cur *factoryv1.AgentRun
	for i := range runs.Items {
		run := &runs.Items[i]
		if run.Spec.WorkItemRef.Name != item.Name || run.Spec.Stage != stage || run.Spec.Unit != unit ||
			factoryv1.IsSuperseded(run.Labels) || run.Labels[factoryv1.RunRoundLabel] != round {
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

// createUnitRun creates a Unit's attempt run (deterministic name, rule 6). A retry also reads the check-failures
// artifact of the previous attempt and, like every run, starts from the item's candidate commit — the code the
// previous attempt produced (ADR-0127).
func (r *WorkItemReconciler) createUnitRun(ctx context.Context, item *factoryv1.WorkItem, compiled *workflow.Compiled, stage workflow.Stage, u units.Unit, ready []factoryv1.Workspace, attempt int, redo unitRedo, failureInput string) error {
	outputs := append([]string{}, stage.Outputs...)
	if !contains(outputs, compiled.UnitResult) {
		outputs = append(outputs, compiled.UnitResult)
	}
	inputs := append([]string{}, stage.Inputs...)
	task := unitTask(stage.Name, u, compiled.UnitResult, outputs)
	if failureInput != "" {
		if !contains(inputs, failureInput) {
			inputs = append(inputs, failureInput)
		}
		if failureInput == CheckFailuresType {
			task += fmt.Sprintf("\nThis is attempt %d: the previous attempt's readiness checks failed. Read the %s input, fix the cause in the code you find (it already holds the previous attempt's changes), and publish a new %s.", attempt, CheckFailuresType, compiled.UnitResult)
		} else {
			task += fmt.Sprintf("\nThis is attempt %d: the previous attempt stopped without delivering its result. Read the %s input for what happened, fix the cause, and publish a new %s.", attempt, failureInput, compiled.UnitResult)
		}
	}
	// A Unit a review loop redoes reads the triggering report and fixes its findings on top of the current candidate
	// (ADR-0179 §3).
	if redo.Units[u.ID] && redo.ReportType != "" {
		if !contains(inputs, redo.ReportType) {
			inputs = append(inputs, redo.ReportType)
		}
		task += fmt.Sprintf("\nThis unit is redone because a review requested changes. Read the %s input, fix its blocking findings that concern this unit in the code you find (it already holds all earlier work), and publish a new %s.", redo.ReportType, compiled.UnitResult)
	}
	labels := runLabels(item)
	labels[factoryv1.RunAttemptLabel] = strconv.Itoa(attempt)
	run := factoryv1.AgentRun{
		ObjectMeta: metav1.ObjectMeta{Name: unitRunName(item, stage.Name, u.ID, attempt), Namespace: item.Namespace, Labels: labels, OwnerReferences: []metav1.OwnerReference{ownerRef(item)}},
		Spec: factoryv1.AgentRunSpec{
			WorkItemRef: factoryv1.LocalRef{Name: item.Name, Namespace: item.Namespace},
			AgentRef:    deref(stage.AgentRef),
			Stage:       stage.Name,
			Step:        u.ID,
			Unit:        u.ID,
			Inputs:      inputs,
			Task:        task,
			Outputs:     outputs,
			Seeds:       seedsFor(ready),
			// The budget is left unset: the agent's own `maxSteps` (or the factory default) applies (ADR-0118 §2).
			TTLSeconds: 900,
		},
	}
	if err := r.Create(ctx, &run); err != nil && !apierrors.IsAlreadyExists(err) {
		return err
	}
	return nil
}

// retryUnit handles a Unit attempt whose readiness checks finished with a failure, under a `check: failed` loop
// (ADR-0156): an infrastructure failure blocks the item without consuming an attempt; otherwise the failures become a
// check-failures artifact and the Unit is re-attempted (only this Unit), or — with no attempts left — the item blocks.
// It reports whether it handled the attempt (false while a check is still pending).
func (r *WorkItemReconciler) retryUnit(ctx context.Context, item *factoryv1.WorkItem, compiled *workflow.Compiled, stage workflow.Stage, u units.Unit, run *factoryv1.AgentRun, ready []factoryv1.Workspace, redo unitRedo) (bool, ctrl.Result, error) {
	attempt := runAttempt(run)
	var failed []factoryv1.CheckRun
	for _, check := range units.Checks(u) {
		repo, name, ok := units.SplitCheck(check)
		if !ok {
			continue
		}
		var cr factoryv1.CheckRun
		err := r.Get(ctx, types.NamespacedName{Namespace: item.Namespace, Name: unitCheckNameFor(item, stage.Name, u.ID, repo, name, run)}, &cr)
		if err != nil {
			return false, ctrl.Result{}, client.IgnoreNotFound(err)
		}
		switch {
		case cr.Status.Phase == factoryv1.CheckRunFailed || cr.Status.Result == factoryv1.CheckFail:
			failed = append(failed, cr)
		case cr.Status.Phase != factoryv1.CheckRunSucceeded:
			return false, ctrl.Result{}, nil // still running
		}
	}
	if len(failed) == 0 {
		return false, ctrl.Result{}, nil
	}
	for _, cr := range failed {
		if cr.Status.FailureClass == factoryv1.FailureClassInfrastructure {
			reason := fmt.Sprintf("unit %s: check %s/%s could not run (infrastructure, no attempt used): %s",
				u.ID, cr.Spec.RepositoryRef.Name, cr.Spec.Check, cr.Status.Message)
			res, err := r.blockHuman(ctx, item, reason, "fix the environment, then restart the stage")
			return true, res, err
		}
	}
	last := fmt.Sprintf("%s/%s failed", failed[0].Spec.RepositoryRef.Name, failed[0].Spec.Check)
	used, err := r.loopAttempts(ctx, item, stage.Name, u.ID)
	if err != nil {
		return true, ctrl.Result{}, err
	}
	if used >= int(stage.Loop.MaxAttempts) {
		res, err := r.blockExhausted(ctx, item, fmt.Sprintf("unit %s of stage %s", u.ID, stage.Name), stage.Loop, last)
		return true, res, err
	}
	if err := r.ensureCheckFailures(ctx, item, stage.Name, run, failed); err != nil {
		return true, ctrl.Result{}, err
	}
	ok, res, cerr := r.consumeRecovery(ctx, item, compiled, factoryv1.RecoveryEntry{
		Run: run.Name, Stage: stage.Name, Step: u.ID, Unit: u.ID, Attempt: int32(attempt + 1),
		Class: factoryv1.FailureClassWork, Reason: last, Action: "check-retry",
	})
	if cerr != nil || !ok {
		return true, res, cerr
	}
	if err := r.createUnitRun(ctx, item, compiled, stage, u, ready, attempt+1, redo, CheckFailuresType); err != nil {
		return true, ctrl.Result{}, err
	}
	item.Status.Phase = phaseRunning
	item.Status.Message = fmt.Sprintf("unit %s attempt %d/%d · %s", u.ID, attempt+1, stage.Loop.MaxAttempts+1, last)
	res, uerr := r.updateStatus(ctx, item)
	return true, res, uerr
}

// checkFailures is the check-failures artifact's content (the ArtifactType's schema).
type checkFailures struct {
	Unit    string              `json:"unit,omitempty"`
	Attempt int                 `json:"attempt"`
	Commit  string              `json:"commit,omitempty"`
	Checks  []checkFailureEntry `json:"checks"`
}

type checkFailureEntry struct {
	Check      string              `json:"check"`
	Repository string              `json:"repository"`
	Scope      string              `json:"scope,omitempty"`
	ExitCode   int                 `json:"exitCode"`
	Message    string              `json:"message,omitempty"`
	Failures   []checkfail.Failure `json:"failures"`
	LogTail    string              `json:"logTail"`
}

// ensureCheckFailures records an attempt's failed checks as a check-failures artifact owned by the item, produced by
// the failed attempt (deterministic name, written once). The log comes from the full live log in the transcript store
// when there is one (the evidence is clipped), bounded by the extractor's tail.
func (r *WorkItemReconciler) ensureCheckFailures(ctx context.Context, item *factoryv1.WorkItem, stage string, run *factoryv1.AgentRun, failed []factoryv1.CheckRun) error {
	name := run.Name + "-check-failures"
	var existing factoryv1.Artifact
	if err := r.Get(ctx, types.NamespacedName{Namespace: item.Namespace, Name: name}, &existing); err == nil {
		return nil
	} else if !apierrors.IsNotFound(err) {
		return err
	}
	sort.Slice(failed, func(i, j int) bool { return failed[i].Name < failed[j].Name })
	body := checkFailures{Unit: run.Spec.Unit, Attempt: runAttempt(run), Commit: run.Status.CheckCommit()}
	for _, cr := range failed {
		log := r.fullCheckLog(ctx, &cr)
		e := checkFailureEntry{Check: cr.Spec.Check, Repository: cr.Spec.RepositoryRef.Name, Message: cr.Status.Message,
			Failures: checkfail.Extract(log), LogTail: checkfail.Tail(log), ExitCode: -1}
		if e.Failures == nil {
			e.Failures = []checkfail.Failure{}
		}
		if ev := cr.Status.Evidence; ev != nil {
			e.ExitCode = ev.ExitCode
		}
		if sc := cr.Status.Scope; sc != nil {
			e.Scope = strings.TrimSpace(sc.Mode + " " + strings.Join(sc.Modules, " "))
		}
		body.Checks = append(body.Checks, e)
	}
	content, err := json.MarshalIndent(body, "", "  ")
	if err != nil {
		return err
	}
	a := factoryv1.Artifact{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: item.Namespace, Labels: runLabels(item), OwnerReferences: []metav1.OwnerReference{ownerRef(item)}},
		Spec: factoryv1.ArtifactSpec{
			WorkItemRef:     factoryv1.LocalRef{Name: item.Name, Namespace: item.Namespace},
			Stage:           stage,
			ArtifactTypeRef: factoryv1.LocalRef{Name: CheckFailuresType, Namespace: item.Namespace},
			Content:         string(content),
			ProducedBy:      &factoryv1.LocalRef{Name: run.Name, Namespace: item.Namespace},
		},
	}
	if err := r.Create(ctx, &a); err != nil && !apierrors.IsAlreadyExists(err) {
		return err
	}
	return nil
}

// fullCheckLog is a check's whole recorded output (the live log in the transcript store), else its clipped evidence.
func (r *WorkItemReconciler) fullCheckLog(ctx context.Context, cr *factoryv1.CheckRun) string {
	if r.CheckLogs != nil {
		if entries, err := r.CheckLogs.Entries(ctx, transcript.CheckLogKey(cr.Name)); err == nil && len(entries) > 0 {
			var b strings.Builder
			for _, e := range entries {
				b.WriteString(e.Content)
			}
			return b.String()
		}
	}
	if cr.Status.Evidence != nil {
		return cr.Status.Evidence.Log
	}
	return cr.Status.Message
}

// incompleteRun reports whether a run ended without recording a declared output (ADR-0176 §3).
func incompleteRun(run *factoryv1.AgentRun) bool {
	c := meta.FindStatusCondition(run.Status.Conditions, OutputsRecordedCondition)
	return c != nil && c.Status == metav1.ConditionFalse
}

// missingOutputMessage is the incomplete run's reason, for the item's message.
func missingOutputMessage(run *factoryv1.AgentRun) string {
	if c := meta.FindStatusCondition(run.Status.Conditions, OutputsRecordedCondition); c != nil {
		return c.Message
	}
	return "a declared output was not recorded"
}

// retryIncompleteUnit treats a Unit attempt that ended without a declared output like a failed attempt (ADR-0176 §3):
// the next attempt starts from its commit through the stage's loop, and when there is no loop or no attempt left the
// item is Blocked with the run's reason — never a silent wait.
func (r *WorkItemReconciler) retryIncompleteUnit(ctx context.Context, item *factoryv1.WorkItem, compiled *workflow.Compiled, stage workflow.Stage, u units.Unit, run *factoryv1.AgentRun, ready []factoryv1.Workspace, redo unitRedo) (ctrl.Result, error) {
	last := fmt.Sprintf("attempt %s: %s", run.Name, missingOutputMessage(run))
	recordRunExport(item, run)
	if stage.Loop == nil {
		return r.blockHuman(ctx, item,
			fmt.Sprintf("unit %s of stage %s is incomplete: %s", u.ID, stage.Name, last),
			"retry the unit or restart the stage to continue")
	}
	used, err := r.loopAttempts(ctx, item, stage.Name, u.ID)
	if err != nil {
		return ctrl.Result{}, err
	}
	if used >= int(stage.Loop.MaxAttempts) {
		return r.blockExhausted(ctx, item, fmt.Sprintf("unit %s of stage %s", u.ID, stage.Name), stage.Loop, last)
	}
	if err := r.ensureAttemptFailure(ctx, item, run); err != nil {
		return ctrl.Result{}, err
	}
	ok, res, err := r.consumeRecovery(ctx, item, compiled, factoryv1.RecoveryEntry{
		Run: run.Name, Stage: stage.Name, Step: u.ID, Unit: u.ID, Attempt: int32(runAttempt(run) + 1),
		Class: factoryv1.FailureClassAgent, Reason: last, Action: "agent-attempt",
	})
	if err != nil || !ok {
		return res, err
	}
	attempt := runAttempt(run)
	if err := r.createUnitRun(ctx, item, compiled, stage, u, ready, attempt+1, redo, AttemptFailureType); err != nil {
		return ctrl.Result{}, err
	}
	item.Status.Phase = phaseRunning
	item.Status.Message = fmt.Sprintf("unit %s attempt %d/%d · %s", u.ID, attempt+1, stage.Loop.MaxAttempts+1, last)
	return r.updateStatus(ctx, item)
}
