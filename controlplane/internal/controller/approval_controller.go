/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package controller

import (
	"context"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/approvalpolicy"
	"github.com/ron96g/beltwise/controlplane/internal/collab"
)

// PolicyDecider is the DecidedBy prefix of an approval policy's decision (ADR-0180 §3).
const PolicyDecider = "policy:"

// ApprovalReconciler mirrors a human's decision into the Approval's status: humans write spec.decision, controllers
// write status (AGENTS.md rule 5).
type ApprovalReconciler struct {
	client.Client
	Scheme *runtime.Scheme
	// Policies evaluates an Approval's effective approval policies (ADR-0180); nil: every gate waits for a human.
	Policies approvalpolicy.Evaluator
	// Events records PolicyApproved; optional.
	Events record.EventRecorder
	// Lock serializes the policy decision with human gate decisions and ownership changes. Optional.
	Lock *collab.Mutex
}

// +kubebuilder:rbac:groups=factory.ai-dlc.io,resources=approvals,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=factory.ai-dlc.io,resources=approvals/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=factory.ai-dlc.io,resources=approvalpolicies,verbs=get;list;watch

// Reconcile keeps status.phase in step with spec.decision.
func (r *ApprovalReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var approval factoryv1.Approval
	if err := r.Get(ctx, req.NamespacedName, &approval); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	done, requeue, err := r.reconcilePolicies(ctx, &approval)
	if done || err != nil {
		return ctrl.Result{RequeueAfter: requeue}, err
	}
	phase := "Pending"
	switch {
	case factoryv1.IsSuperseded(approval.Labels):
		// A restart superseded the open approval: it can no longer be acted on (ADR-0133).
		phase = "Superseded"
	case approval.Spec.Decision == "approve":
		phase = "Approved"
	case approval.Spec.Decision == "reject":
		phase = "Rejected"
	}
	if approval.Status.Phase == phase {
		return ctrl.Result{RequeueAfter: requeue}, nil
	}
	approval.Status.Phase = phase
	return ctrl.Result{RequeueAfter: requeue}, r.Status().Update(ctx, &approval)
}

// reconcilePolicies evaluates the Approval's effective approval policies once (ADR-0180 §3), records every result, and
// — when the first passing policy enforces — decides `approve` as `policy:<name>`. It never rejects. done reports that
// the Approval was written and the reconcile should stop (the write triggers the next one).
func (r *ApprovalReconciler) reconcilePolicies(ctx context.Context, a *factoryv1.Approval) (bool, time.Duration, error) {
	if a.Spec.Decision != "" || factoryv1.IsSuperseded(a.Labels) {
		// Decided (by a human while the policies waited) or superseded: nothing is waiting any more.
		if a.Status.PolicyWaiting != "" {
			a.Status.PolicyWaiting = ""
			return true, 0, r.Status().Update(ctx, a)
		}
		return false, 0, nil
	}
	if len(a.Spec.PolicyRefs) == 0 || r.Policies == nil {
		return false, 0, nil
	}
	if !a.Status.PolicyEvaluated {
		d := r.Policies.Evaluate(ctx, approvalpolicy.Gate{
			Namespace: a.Namespace, Item: a.Spec.WorkItemRef.Name, Workflow: a.Spec.Workflow, Stage: a.Spec.Stage,
			GateType: a.Spec.GateType, Repositories: a.Spec.Repositories, Commit: a.Spec.Commit, PolicyRefs: a.Spec.PolicyRefs,
		})
		if d.Pending {
			// A check of the candidate still runs (or is still to run) and nothing failed definitely: say so, and
			// decide once the checks are terminal.
			waiting := pendingReason(d)
			if a.Status.PolicyWaiting != waiting {
				a.Status.PolicyWaiting = waiting
				return true, policyPendingRequeue, r.Status().Update(ctx, a)
			}
			return false, policyPendingRequeue, nil
		}
		a.Status.PolicyWaiting = ""
		a.Status.PolicyEvaluated = true
		a.Status.Policies = nil
		for _, res := range d.Results {
			a.Status.Policies = append(a.Status.Policies, policyResult(res))
		}
		a.Status.Policy = nil
		if d.Winner != nil {
			w := policyResult(*d.Winner)
			a.Status.Policy = &w
		}
		if a.Status.Phase == "" {
			a.Status.Phase = "Pending"
		}
		return true, 0, r.Status().Update(ctx, a)
	}
	w := a.Status.Policy
	if w == nil || !w.Passed || w.Mode != approvalpolicy.ModeEnforce {
		return false, 0, nil
	}
	// Serialize the policy decision with human gate decisions and ownership changes.
	if r.Lock != nil {
		r.Lock.Lock()
		defer r.Lock.Unlock()
	}
	// The recorded enforcing winner decides; an optimistic lock lets a human's concurrent decision win.
	base := a.DeepCopy()
	a.Spec.Decision = "approve"
	a.Spec.DecidedBy = PolicyDecider + w.Name
	a.Spec.Comment = "auto-approved by approval policy " + w.Name
	if err := r.Patch(ctx, a, client.MergeFromWithOptions(base, client.MergeFromWithOptimisticLock{})); err != nil {
		return true, 0, err
	}
	if r.Events != nil {
		r.Events.Eventf(a, corev1.EventTypeNormal, "PolicyApproved", "approval policy %s approved gate %s", w.Name, a.Spec.Stage)
	}
	return true, 0, nil
}

// policyPendingRequeue is how often a gate waiting on a running check is re-evaluated.
const policyPendingRequeue = 15 * time.Second

func pendingReason(d approvalpolicy.Decision) string {
	for _, r := range d.Results {
		if r.Pending {
			return r.Name + ": " + r.Reason
		}
	}
	return "waiting for checks"
}

func policyResult(r approvalpolicy.Result) factoryv1.ApprovalPolicyResult {
	out := factoryv1.ApprovalPolicyResult{Name: r.Name, Generation: r.Generation, Mode: r.Mode, Passed: r.Passed, Reason: r.Reason,
		WouldApprove: r.Passed && r.Mode == approvalpolicy.ModeDryRun}
	for _, s := range r.Signals {
		out.Signals = append(out.Signals, factoryv1.ApprovalSignalResult{Name: s.Name, Result: s.Result, Reason: s.Reason})
	}
	return out
}

// SetupWithManager sets up the controller with the Manager.
func (r *ApprovalReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&factoryv1.Approval{}).
		Named("approval").
		Complete(r)
}
