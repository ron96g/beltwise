package controller

import (
	"context"
	"fmt"
	"sort"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/decisions"
	"github.com/ron96g/beltwise/controlplane/internal/obligations"
	"github.com/ron96g/beltwise/controlplane/internal/retro"
	"github.com/ron96g/beltwise/controlplane/internal/workflow"
)

// DecisionArtifactAnnotation names the artifact whose decision sheet a decisions Clarification asks about (ADR-0139 §1).
// It is an annotation, not a label: an artifact name can exceed a label value's 63-byte limit.
const DecisionArtifactAnnotation = "factory.ai-dlc.io/decision-artifact"

// decisionSheet reads a plan's open decisions (`decisions[]`); see internal/decisions.
func decisionSheet(content string) []factoryv1.DecisionQuestion { return decisions.Sheet(content) }

// decisionsClarificationName is the deterministic name of the Clarification a stage visit's decision sheet creates.
func decisionsClarificationName(item *factoryv1.WorkItem, stage string) string {
	return fmt.Sprintf("%s-%s-decisions-r%d", item.Name, stage, item.Status.Round)
}

// reconcileDecisions suspends a stage whose output carries a decision sheet with unresolved required decisions
// (ADR-0139 §1): it creates one Clarification per stage visit (deterministic name, owned by the item, labelled with the
// artifact), blocks the item until a human answers, and then re-runs the stage once with the answers delivered as an
// input. Answers whose decision is unchanged are preserved, so a regenerated sheet with the same decisions does not ask
// again. Answering never approves anything: the stage then continues to its gate. done reports whether the caller must
// stop (the item is suspended or re-entered).
func (r *WorkItemReconciler) reconcileDecisions(ctx context.Context, item *factoryv1.WorkItem, stage workflow.Stage) (ctrl.Result, bool, error) {
	sheet, artifact, err := r.stageDecisionSheet(ctx, item, stage.Name)
	if err != nil || len(sheet) == 0 {
		return ctrl.Result{}, false, err
	}
	ledger, err := r.decisionLedger(ctx, item)
	if err != nil {
		return ctrl.Result{}, true, err
	}
	name := decisionsClarificationName(item, stage.Name)
	var current factoryv1.Clarification
	getErr := r.Get(ctx, types.NamespacedName{Namespace: item.Namespace, Name: name}, &current)
	if getErr == nil && !factoryv1.IsSuperseded(current.Labels) {
		// Answered — or every required decision it asks was decided meanwhile (ADR-0149 §5): re-run the stage once (a
		// fresh round) so the plan is regenerated with the decisions.
		if len(current.Spec.DecisionAnswers) > 0 || len(current.Spec.Answers) >= len(current.Spec.Questions) || allDecided(current.Spec.Decisions, ledger) {
			res, err := r.enterStage(ctx, item, stage.Name, "")
			return res, true, err
		}
		item.Status.Phase = phaseBlocked
		item.Status.Message = "waiting for your decisions"
		res, err := r.updateStatus(ctx, item)
		return res, true, err
	}
	if getErr != nil && !apierrors.IsNotFound(getErr) {
		return ctrl.Result{}, true, getErr
	}

	// Only decisions without a ledger entry are asked (by id, ADR-0149 §4): an answered decision is decided.
	open := make([]factoryv1.DecisionQuestion, 0, len(sheet))
	for _, d := range sheet {
		if _, decided := ledger[d.ID]; !decided {
			open = append(open, d)
		}
	}
	if allDecided(open, ledger) {
		return ctrl.Result{}, false, nil
	}
	sheet = open
	questions := make([]string, 0, len(sheet))
	for _, d := range sheet {
		questions = append(questions, d.Question)
	}
	cl := factoryv1.Clarification{
		ObjectMeta: metav1.ObjectMeta{
			Name:            name,
			Namespace:       item.Namespace,
			Annotations:     map[string]string{DecisionArtifactAnnotation: artifact},
			OwnerReferences: []metav1.OwnerReference{ownerRef(item)},
		},
		Spec: factoryv1.ClarificationSpec{
			WorkItemRef: factoryv1.LocalRef{Name: item.Name, Namespace: item.Namespace},
			Stage:       stage.Name,
			Questions:   questions,
			Decisions:   sheet,
		},
	}
	if err := r.Create(ctx, &cl); err != nil && !apierrors.IsAlreadyExists(err) {
		return ctrl.Result{}, true, err
	}
	item.Status.Phase = phaseBlocked
	item.Status.Message = "waiting for your decisions"
	res, err := r.updateStatus(ctx, item)
	return res, true, err
}

// stageDecisionSheet is the newest live artifact of the stage that carries a decision sheet, with its name.
func (r *WorkItemReconciler) stageDecisionSheet(ctx context.Context, item *factoryv1.WorkItem, stage string) ([]factoryv1.DecisionQuestion, string, error) {
	var list factoryv1.ArtifactList
	if err := r.List(ctx, &list, client.InNamespace(item.Namespace)); err != nil {
		return nil, "", err
	}
	var newest *factoryv1.Artifact
	for i := range list.Items {
		a := &list.Items[i]
		if a.Spec.WorkItemRef.Name != item.Name || a.Spec.Stage != stage || factoryv1.IsSuperseded(a.Labels) {
			continue
		}
		if len(decisionSheet(a.Spec.Content)) == 0 {
			continue
		}
		if newest == nil || a.CreationTimestamp.After(newest.CreationTimestamp.Time) ||
			(a.CreationTimestamp.Equal(&newest.CreationTimestamp) && a.Name > newest.Name) {
			newest = a
		}
	}
	if newest == nil {
		return nil, "", nil
	}
	return decisionSheet(newest.Spec.Content), newest.Name, nil
}

// decisionLedger is the item's decided decisions (ADR-0149 §1).
func (r *WorkItemReconciler) decisionLedger(ctx context.Context, item *factoryv1.WorkItem) (decisions.Ledger, error) {
	var list factoryv1.ClarificationList
	if err := r.List(ctx, &list, client.InNamespace(item.Namespace)); err != nil {
		return nil, err
	}
	return decisions.Build(item.Name, list.Items), nil
}

// allDecided reports whether no required decision is left without a ledger entry.
func allDecided(sheet []factoryv1.DecisionQuestion, ledger decisions.Ledger) bool {
	for _, d := range sheet {
		if _, ok := ledger[d.ID]; d.Required && !ok {
			return false
		}
	}
	return true
}

// reviewerChecklist is the pull request's reviewer checklist: the item's manual obligations with the AI code review's
// verdicts and the human decisions (ADR-0153).
func (r *WorkItemReconciler) reviewerChecklist(ctx context.Context, item *factoryv1.WorkItem) (string, error) {
	var list factoryv1.ArtifactList
	if err := r.List(ctx, &list, client.InNamespace(item.Namespace)); err != nil {
		return "", err
	}
	var approvals factoryv1.ApprovalList
	if err := r.List(ctx, &approvals, client.InNamespace(item.Namespace)); err != nil {
		return "", err
	}
	auto := AutoApprovalNote(item.Name, approvals.Items)
	// A retrospective's pull request states each accepted action item's measurable effect (ADR-0196 §5).
	if accepted, err := acceptedActionItems(ctx, r.Client, item); err != nil {
		return "", err
	} else if effects := retro.EffectsTable(accepted); effects != "" {
		auto = strings.TrimSpace(effects+"\n"+auto) + "\n"
	}
	items := obligations.ForItem(list.Items, item.Name)
	if len(items) == 0 {
		return auto, nil
	}
	items = obligations.WithVerdicts(items, obligations.Newest(list.Items, item.Name, "code-review-report"))
	ledger, err := r.decisionLedger(ctx, item)
	if err != nil {
		return "", err
	}
	checklist := obligations.Checklist(items, ledger)
	if auto != "" {
		checklist += "\n" + auto
	}
	return checklist, nil
}

// AutoApprovalNote states, for the pull request, every live gate of the item an approval policy approved: by which
// policy and with which signals (ADR-0180 §3). Empty when no gate was auto-approved.
func AutoApprovalNote(item string, approvals []factoryv1.Approval) string {
	var auto []factoryv1.Approval
	for _, a := range approvals {
		if a.Spec.WorkItemRef.Name == item && !factoryv1.IsSuperseded(a.Labels) && a.Spec.Decision == "approve" &&
			strings.HasPrefix(a.Spec.DecidedBy, PolicyDecider) {
			auto = append(auto, a)
		}
	}
	if len(auto) == 0 {
		return ""
	}
	sort.Slice(auto, func(i, j int) bool { return auto[i].Name < auto[j].Name })
	var b strings.Builder
	b.WriteString("## Auto-approved gates\n\nNo human approved these gates; an approval policy did (ADR-0180).\n\n")
	for _, a := range auto {
		name := strings.TrimPrefix(a.Spec.DecidedBy, PolicyDecider)
		fmt.Fprintf(&b, "- Gate **%s** was auto-approved by approval policy `%s`", a.Spec.Stage, name)
		if p := a.Status.Policy; p != nil && p.Name == name {
			var sig []string
			for _, s := range p.Signals {
				sig = append(sig, fmt.Sprintf("%s: %s (%s)", s.Name, s.Result, s.Reason))
			}
			fmt.Fprintf(&b, " (generation %d): %s", p.Generation, strings.Join(sig, "; "))
		}
		b.WriteString("\n")
	}
	return b.String()
}
