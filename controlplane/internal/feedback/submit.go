// Package feedback submits an item's draft inline-feedback notes as one batch (ADR-0140 §2). It is the adapter behind
// the UI API's FeedbackSubmitter port: it plans what the batch does from the item's state and its compiled workflow —
// reject the human gate the item waits at when that gate sends the item back to the earliest producing stage (or
// earlier), else restart from the earliest producing stage (and step) — and performs it through the existing Decider
// (M25) and Restarter (M24/M27). Drafts are marked submitted first and unmarked again if the action fails.
package feedback

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/tools/record"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/auth"
	"github.com/ron96g/beltwise/controlplane/internal/ui"
	"github.com/ron96g/beltwise/controlplane/internal/workflow"
)

// Submitter plans and submits draft notes.
type Submitter struct {
	Client    client.Client
	Decider   ui.Decider
	Restarter ui.Restarter
	// Events records FeedbackSubmitted on the item; nil records none.
	Events record.EventRecorder
}

// plan is the resolved action with the drafts it covers.
type plan struct {
	summary ui.FeedbackPlanSummary
	drafts  []factoryv1.Feedback
	item    factoryv1.WorkItem
}

// Plan says what submitting the item's drafts would do; nil when there are none.
func (s *Submitter) Plan(ctx context.Context, namespace, item string) (*ui.FeedbackPlanSummary, error) {
	p, err := s.plan(ctx, namespace, item)
	if err != nil || p == nil {
		return nil, err
	}
	return &p.summary, nil
}

func (s *Submitter) plan(ctx context.Context, namespace, name string) (*plan, error) {
	var item factoryv1.WorkItem
	if err := s.Client.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, &item); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, fmt.Errorf("work item %q: %w", name, ui.ErrNotFound)
		}
		return nil, err
	}
	var list factoryv1.FeedbackList
	if err := s.Client.List(ctx, &list, client.InNamespace(namespace)); err != nil {
		return nil, err
	}
	var drafts []factoryv1.Feedback
	for _, fb := range list.Items {
		if fb.Spec.WorkItemRef.Name == name && !fb.Spec.Submitted {
			drafts = append(drafts, fb)
		}
	}
	if len(drafts) == 0 {
		return nil, nil
	}
	compiled, err := s.compile(ctx, &item)
	if err != nil {
		return nil, err
	}
	order := map[string]int{}
	for i, st := range compiled.Stages {
		order[st.Name] = i
	}
	// The earliest producing stage of the batch, and — when every note on it targets a declared step — the earliest
	// such step (a later step restart keeps the earlier steps, M27).
	earliest := ""
	for _, d := range drafts {
		st := d.Spec.ProducedBy.Stage
		if _, ok := order[st]; !ok {
			continue
		}
		if earliest == "" || order[st] < order[earliest] {
			earliest = st
		}
	}
	if earliest == "" {
		return nil, fmt.Errorf("the draft notes are on output of no workflow stage: %w", ui.ErrInvalid)
	}
	step := earliestStep(compiled, earliest, drafts)
	p := &plan{drafts: drafts, item: item, summary: ui.FeedbackPlanSummary{Drafts: len(drafts), Stage: earliest, Step: step}}

	// At a human gate whose reject route goes to the earliest producing stage or earlier: reject the gate.
	if string(item.Status.Phase) == "AwaitingApproval" {
		if next, end := compiled.RejectRoute(item.Status.Stage); !end && next != "" {
			if idx, ok := order[next]; ok && idx <= order[earliest] {
				if approval, err := s.openApproval(ctx, &item); err == nil && approval != "" {
					p.summary.Action = "reject"
					p.summary.Gate = item.Status.Stage
					p.summary.Approval = approval
					p.summary.Stage = next
					p.summary.Step = ""
					p.summary.Summary = fmt.Sprintf("Submit will reject gate %s and send the item back to %s.", item.Status.Stage, next)
					return p, nil
				}
			}
		}
	}
	p.summary.Action = "restart"
	if step != "" {
		p.summary.Summary = fmt.Sprintf("Submit will restart stage %s at step %s.", earliest, step)
	} else {
		p.summary.Summary = fmt.Sprintf("Submit will restart stage %s.", earliest)
	}
	return p, nil
}

// earliestStep is the earliest declared step of the stage the notes on it target, or "" (a stage restart) when the
// stage has fewer than two steps, a note targets no declared step, or the earliest is the first step.
func earliestStep(compiled *workflow.Compiled, stage string, drafts []factoryv1.Feedback) string {
	st, _ := compiled.Get(stage)
	if len(st.Steps) < 2 {
		return ""
	}
	index := map[string]int{}
	for i, s := range st.Steps {
		index[s.Name] = i
	}
	best := -1
	for _, d := range drafts {
		if d.Spec.ProducedBy.Stage != stage {
			continue
		}
		i, ok := index[d.Spec.ProducedBy.Step]
		if !ok {
			return ""
		}
		if best < 0 || i < best {
			best = i
		}
	}
	if best <= 0 {
		return ""
	}
	return st.Steps[best].Name
}

// Submit marks the drafts submitted with one batch id and performs the plan; a failed action unmarks the batch. The
// actor is the authenticated caller: the reject path (which decides a gate) enforces the gate's approver roles with
// the actor's mapped internal roles, exactly as the direct decide route does (ADR-0223).
func (s *Submitter) Submit(ctx context.Context, namespace, item string, actor auth.Principal) (*ui.FeedbackPlanSummary, error) {
	by := ui.ConsolePrincipal
	enforce := false
	if actor.Issuer != "" && actor.Subject != "" {
		by = actor.AuditName()
		enforce = true
	}
	p, err := s.plan(ctx, namespace, item)
	if err != nil {
		return nil, err
	}
	if p == nil {
		return nil, fmt.Errorf("the item has no draft notes: %w", ui.ErrInvalid)
	}
	batch, err := batchID()
	if err != nil {
		return nil, err
	}
	var marked []factoryv1.Feedback
	for i := range p.drafts {
		d := p.drafts[i]
		d.Spec.Submitted, d.Spec.Batch, d.Spec.SubmittedBy = true, batch, by
		if err := s.Client.Update(ctx, &d); err != nil {
			s.unmark(ctx, marked)
			return nil, conflict(err)
		}
		marked = append(marked, d)
	}
	if err := s.perform(ctx, namespace, p, by, actor.Roles, enforce); err != nil {
		s.unmark(ctx, marked)
		return nil, err
	}
	if s.Events != nil {
		s.Events.Event(&p.item, corev1.EventTypeNormal, "FeedbackSubmitted",
			fmt.Sprintf("%d inline feedback note(s) submitted as batch %s: %s", len(marked), batch, p.summary.Summary))
	}
	return &p.summary, nil
}

func (s *Submitter) perform(ctx context.Context, namespace string, p *plan, by string, roles []string, enforce bool) error {
	if p.summary.Action == "reject" {
		return s.Decider.Decide(ctx, namespace, p.summary.Approval, ui.Decision{
			Decision: "reject", Reason: rejectReason(p.drafts), By: by, Roles: roles, EnforceApprovers: enforce,
		})
	}
	_, err := s.Restarter.Restart(ctx, namespace, p.item.Name, p.summary.Stage, p.summary.Step)
	return err
}

// rejectReason is the gate's reject comment: the count and each note (the notes themselves reach the runs as feedback).
func rejectReason(drafts []factoryv1.Feedback) string {
	sorted := append([]factoryv1.Feedback(nil), drafts...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].CreationTimestamp.Before(&sorted[j].CreationTimestamp) })
	var b strings.Builder
	fmt.Fprintf(&b, "Changes requested through %d inline feedback note(s):\n", len(sorted))
	for _, d := range sorted {
		if q := strings.TrimSpace(d.Spec.Quote); q != "" {
			fmt.Fprintf(&b, "\n> %s\n", strings.ReplaceAll(q, "\n", "\n> "))
		}
		fmt.Fprintf(&b, "%s\n", strings.TrimSpace(d.Spec.Comment))
	}
	return b.String()
}

// unmark returns submitted notes to drafts (best effort: a note that cannot be read back stays as it is).
func (s *Submitter) unmark(ctx context.Context, marked []factoryv1.Feedback) {
	for _, m := range marked {
		var fb factoryv1.Feedback
		if err := s.Client.Get(ctx, client.ObjectKeyFromObject(&m), &fb); err != nil {
			continue
		}
		fb.Spec.Submitted, fb.Spec.Batch, fb.Spec.SubmittedBy = false, "", ""
		_ = s.Client.Update(ctx, &fb)
	}
}

func (s *Submitter) openApproval(ctx context.Context, item *factoryv1.WorkItem) (string, error) {
	var list factoryv1.ApprovalList
	if err := s.Client.List(ctx, &list, client.InNamespace(item.Namespace)); err != nil {
		return "", err
	}
	for _, a := range list.Items {
		if a.Spec.WorkItemRef.Name == item.Name && a.Spec.Stage == item.Status.Stage && a.Spec.Decision == "" && !factoryv1.IsSuperseded(a.Labels) {
			return a.Name, nil
		}
	}
	return "", nil
}

func (s *Submitter) compile(ctx context.Context, item *factoryv1.WorkItem) (*workflow.Compiled, error) {
	if item.Spec.WorkflowRef == nil {
		return nil, fmt.Errorf("work item %q has no workflow: %w", item.Name, ui.ErrInvalid)
	}
	ns := item.Spec.WorkflowRef.Namespace
	if ns == "" {
		ns = item.Namespace
	}
	var wf factoryv1.Workflow
	if err := s.Client.Get(ctx, client.ObjectKey{Namespace: ns, Name: item.Spec.WorkflowRef.Name}, &wf); err != nil {
		return nil, err
	}
	return workflow.Compile(&wf)
}

func conflict(err error) error {
	if apierrors.IsConflict(err) {
		return fmt.Errorf("a note changed concurrently, reload and retry: %w", ui.ErrConflict)
	}
	return err
}

func batchID() (string, error) {
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return fmt.Sprintf("%s-%s", time.Now().UTC().Format("20060102t150405"), hex.EncodeToString(b)), nil
}
