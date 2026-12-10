package controller

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/fanout"
	"github.com/ron96g/beltwise/controlplane/internal/modelselect"
	"github.com/ron96g/beltwise/controlplane/internal/workflow"
)

// fanOutWait is how often a fan-out step waiting for a free slot re-checks (runs of other items free slots too, and
// those do not trigger this item's reconcile).
const fanOutWait = 5 * time.Second

// branchSources is the branch-source registry (rule 4); nil means the built-in registry.
func (r *WorkItemReconciler) branchSources() *fanout.Registry {
	if r.BranchSources != nil {
		return r.BranchSources
	}
	return fanout.Default()
}

// stepInputs are a step's declared inputs, else the stage's.
func stepInputs(stage workflow.Stage, step workflow.Step) []string {
	if len(step.Inputs) > 0 {
		return step.Inputs
	}
	return stage.Inputs
}

// reconcileFanOut drives a fan-out step (ADR-0170 §2/§3): it creates the branch runs of the current round, at most
// maxParallel unfinished at once and within the global cap, and reports done once every branch is terminal. A failed
// branch is not retried and does not fail the item; when no branch succeeded the item is Blocked with their reasons.
// Names are deterministic per (item, stage, step, branch, round), so a control-plane restart creates only the missing
// branches (rule 6).
func (r *WorkItemReconciler) reconcileFanOut(ctx context.Context, item *factoryv1.WorkItem, stage workflow.Stage, step workflow.Step, ready []factoryv1.Workspace, kept bool) (ctrl.Result, bool, error) {
	var runs factoryv1.AgentRunList
	if err := r.List(ctx, &runs, client.InNamespace(item.Namespace)); err != nil {
		return ctrl.Result{}, false, err
	}
	if kept {
		// A restart from a later step keeps this step's newest live round when one branch of it succeeded.
		for _, run := range fanout.NewestRound(runs.Items, item.Name, stage.Name, step.Name) {
			if run.Status.Phase == factoryv1.RunSucceeded {
				return ctrl.Result{}, true, nil
			}
		}
	}
	branches, err := r.resolveBranches(ctx, item, stage, step)
	if err != nil {
		// A human fixes the source (or the workflow) and restarts the step (ADR-0156: Blocked, never Failed).
		item.Status.Phase = phaseBlocked
		item.Status.Message = fmt.Sprintf("fan-out step %s: its branches could not be resolved: %v; restart the step", step.Name, err)
		res, uerr := r.updateStatus(ctx, item)
		return res, false, uerr
	}
	byName := map[string]*factoryv1.AgentRun{}
	for i := range runs.Items {
		byName[runs.Items[i].Name] = &runs.Items[i]
	}
	expanded, families, err := r.expandBranches(ctx, item, stage, step, branches, runs.Items)
	if err != nil {
		return ctrl.Result{}, false, err
	}
	unfinished := 0
	var missing []expandedBranch
	var failed []string
	succeeded := 0
	for _, b := range expanded {
		run, ok := byName[b.runName(item, stage, step)]
		switch {
		case !ok:
			missing = append(missing, b)
		case !fanout.Terminal(run):
			unfinished++
		case run.Status.Phase == factoryv1.RunSucceeded:
			succeeded++
		default:
			failed = append(failed, fmt.Sprintf("%s: %s", fanout.BranchID(b.Name, b.Family), fanout.FailureReason(run)))
		}
	}
	if len(missing) > 0 {
		slots := fanout.MaxParallel(*step.FanOut) - unfinished
		if r.MaxConcurrentBranches > 0 {
			if global := r.MaxConcurrentBranches - runningBranches(runs.Items); global < slots {
				slots = global
			}
		}
		for i := 0; i < slots && i < len(missing); i++ {
			b := missing[i]
			run := newBranchRun(item, stage, step, b, ready)
			pin := b.Family
			if pin == "" && len(families) == 1 {
				pin = families[0]
			}
			sel, err := r.modelSelection(ctx, item, step, b.slot, pin, families)
			if err != nil {
				return ctrl.Result{}, false, err
			}
			run.Spec.ModelSelection = sel
			if err := r.Create(ctx, &run); err != nil && !apierrors.IsAlreadyExists(err) {
				return ctrl.Result{}, false, err
			}
		}
		item.Status.Phase = phaseRunning
		item.Status.Message = fmt.Sprintf("fan-out step %s: %d of %d branches finished", step.Name, succeeded+len(failed), len(expanded))
		res, err := r.updateStatus(ctx, item)
		if slots < len(missing) && err == nil {
			res.RequeueAfter = fanOutWait
		}
		return res, false, err
	}
	if unfinished > 0 {
		item.Status.Phase = phaseRunning
		item.Status.Message = fmt.Sprintf("fan-out step %s: %d of %d branches finished", step.Name, succeeded+len(failed), len(expanded))
		res, err := r.updateStatus(ctx, item)
		return res, false, err
	}
	if succeeded == 0 {
		// Nothing to judge: a human restarts the step (ADR-0170 §3).
		item.Status.Phase = phaseBlocked
		item.Status.Message = fmt.Sprintf("fan-out step %s: no branch succeeded — %s; restart the step", step.Name, strings.Join(failed, "; "))
		res, err := r.updateStatus(ctx, item)
		return res, false, err
	}
	return ctrl.Result{}, true, nil
}

// resolveBranches resolves the step's branches through its registered source.
func (r *WorkItemReconciler) resolveBranches(ctx context.Context, item *factoryv1.WorkItem, stage workflow.Stage, step workflow.Step) ([]fanout.Branch, error) {
	src, ok := r.branchSources().Get(step.FanOut.Source)
	if !ok {
		return nil, fmt.Errorf("fan-out step %q: branch source %q is not registered", step.Name, step.FanOut.Source)
	}
	return src.Branches(ctx, fanout.Request{Item: item, Stage: stage.Name, Step: step.Name, Spec: *step.FanOut})
}

// runningBranches counts the unfinished, live fan-out branch runs the manager sees (the global cap, ADR-0170 §2).
func runningBranches(runs []factoryv1.AgentRun) int {
	n := 0
	for i := range runs {
		if runs[i].Spec.FanOut != nil && !fanout.Terminal(&runs[i]) && !factoryv1.IsSuperseded(runs[i].Labels) {
			n++
		}
	}
	return n
}

// newBranchRun builds one branch's AgentRun: the branch's agent, skills and tier, the step's inputs, the step's output
// and a task naming the branch and its focus.
func newBranchRun(item *factoryv1.WorkItem, stage workflow.Stage, step workflow.Step, b expandedBranch, ready []factoryv1.Workspace) factoryv1.AgentRun {
	outputs := []string{step.FanOut.Output}
	task := stepTask(stage.Name, step.Name, outputs, nil)
	task += fmt.Sprintf(" You are the %q branch of a parallel review: one specialist among several; a judge merges the branches' outputs.", b.Name)
	if b.Family != "" {
		task += " The same specialty also runs on other model families; review independently."
	}
	if b.Focus != "" {
		task += " Focus: " + b.Focus
	}
	return factoryv1.AgentRun{
		ObjectMeta: metav1.ObjectMeta{
			Name:            b.runName(item, stage, step),
			Namespace:       item.Namespace,
			Labels:          runLabels(item),
			OwnerReferences: []metav1.OwnerReference{ownerRef(item)},
		},
		Spec: factoryv1.AgentRunSpec{
			WorkItemRef: factoryv1.LocalRef{Name: item.Name, Namespace: item.Namespace},
			AgentRef:    b.AgentRef,
			SkillRefs:   b.SkillRefs,
			Stage:       stage.Name,
			Step:        step.Name,
			FanOut:      &factoryv1.RunFanOut{Step: step.Name, Branch: b.Name, Family: b.Family},
			ModelTier:   branchTier(b.Branch, step),
			Inputs:      stepInputs(stage, step),
			Task:        task,
			Outputs:     outputs,
			Seeds:       seedsFor(ready),
			MaxSteps:    step.MaxSteps,
			TTLSeconds:  900,
		},
	}
}

// branchTier is the branch's own tier, else the fan-out step's (the only tier when the step spreads, ADR-0188 §3).
func branchTier(b fanout.Branch, step workflow.Step) string {
	if b.ModelTier != "" {
		return b.ModelTier
	}
	return step.ModelTier
}

// expandedBranch is one run of a fan-out round: a declared branch, and under each-family the family it is pinned to.
type expandedBranch struct {
	fanout.Branch
	Family string
	// slot is the declared branch's index (the families spread's round-robin slot).
	slot int
}

// runName is the run's deterministic name; an each-family run's id `<branch>@<family>` is DNS-mapped (ADR-0207).
func (b expandedBranch) runName(item *factoryv1.WorkItem, stage workflow.Stage, step workflow.Step) string {
	return fanout.RunName(item.Name, stage.Name, step.Name, fanout.BranchID(b.Name, b.Family), item.Status.Round)
}

// expandBranches lists the round's runs: one per declared branch, or under each-family one per (branch, family) of the
// family set recorded for the round (ADR-0207). The set is resolved once — from the round's existing runs, else the
// status record, else the pool — so a reconcile or a manager restart never re-expands a round differently. One family
// (or none) runs every branch once. It returns the set (empty without each-family).
func (r *WorkItemReconciler) expandBranches(ctx context.Context, item *factoryv1.WorkItem, stage workflow.Stage, step workflow.Step, branches []fanout.Branch, runs []factoryv1.AgentRun) ([]expandedBranch, []string, error) {
	var families []string
	if step.EachFamily {
		var err error
		if families, err = r.fanOutFamilies(ctx, item, stage, step, runs); err != nil {
			return nil, nil, err
		}
	}
	var out []expandedBranch
	for i, b := range branches {
		if len(families) < 2 {
			out = append(out, expandedBranch{Branch: b, slot: i})
			continue
		}
		for _, f := range families {
			out = append(out, expandedBranch{Branch: b, Family: f, slot: i})
		}
	}
	return out, families, nil
}

// fanOutFamilies is the round's recorded family set, resolving and recording it (status.fanOutFamilies) on first use.
func (r *WorkItemReconciler) fanOutFamilies(ctx context.Context, item *factoryv1.WorkItem, stage workflow.Stage, step workflow.Step, runs []factoryv1.AgentRun) ([]string, error) {
	round := item.Status.Round
	idx := slices.IndexFunc(item.Status.FanOutFamilies, func(f factoryv1.FanOutFamilies) bool { return f.Stage == stage.Name && f.Step == step.Name })
	if idx >= 0 && item.Status.FanOutFamilies[idx].Round == round {
		return item.Status.FanOutFamilies[idx].Families, nil
	}
	// A run of this round already created records the set it was expanded over (a status write lost before a crash).
	for i := range runs {
		run := &runs[i]
		if run.Spec.WorkItemRef.Name == item.Name && run.Spec.Stage == stage.Name && run.Spec.FanOut != nil && run.Spec.FanOut.Step == step.Name &&
			run.Labels[factoryv1.RunRoundLabel] == fmt.Sprint(round) && run.Spec.ModelSelection != nil && !factoryv1.IsSuperseded(run.Labels) {
			r.recordFanOutFamilies(item, idx, factoryv1.FanOutFamilies{Stage: stage.Name, Step: step.Name, Round: round, Families: run.Spec.ModelSelection.Families})
			return run.Spec.ModelSelection.Families, nil
		}
	}
	avoid, err := r.avoidFamilies(ctx, item, step)
	if err != nil {
		return nil, err
	}
	var pool []modelselect.Candidate
	if r.ModelPool != nil {
		// A pool error expands over nothing: every branch runs once and the run-level choice warns (MM1).
		if res, err := r.ModelPool.Candidates(ctx, step.ModelTier); err == nil {
			pool = res.Candidates
		}
	}
	exp := modelselect.EachFamily(pool, avoid)
	rec := factoryv1.FanOutFamilies{Stage: stage.Name, Step: step.Name, Round: round, Families: exp.Families,
		Diversity: factoryv1.ModelDiversity(exp.Diversity), Reason: exp.Reason}
	r.recordFanOutFamilies(item, idx, rec)
	if exp.Diversity == modelselect.Unmet && r.Events != nil {
		r.Events.Eventf(item, "Warning", ModelDiversityUnmetReason, "fan-out step %s: %s", step.Name, exp.Reason)
	}
	return exp.Families, nil
}

// recordFanOutFamilies keeps one record per stage/step (the newest round), replacing the one at idx.
func (r *WorkItemReconciler) recordFanOutFamilies(item *factoryv1.WorkItem, idx int, rec factoryv1.FanOutFamilies) {
	if idx >= 0 {
		item.Status.FanOutFamilies[idx] = rec
		return
	}
	item.Status.FanOutFamilies = append(item.Status.FanOutFamilies, rec)
}
