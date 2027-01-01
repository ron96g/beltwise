package controller

import (
	"context"
	"errors"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/predicate"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/autorebase"
	"github.com/ron96g/beltwise/controlplane/internal/itemstate"
	"github.com/ron96g/beltwise/controlplane/internal/repository"
	"github.com/ron96g/beltwise/controlplane/internal/ui"
)

// AutoRebaseReconciler re-reviews a pull request item at its source's new head without a human click, while the review
// is still before its verdict and the repository opts in (ADR-0211). It acts only through the Rebaser port — the
// console's "Re-review at latest" path — with a restart id derived from the head, so it restarts once per head however
// often it reconciles; the settle window is a requeue, never a wait inside the process.
type AutoRebaseReconciler struct {
	client.Client
	Repositories repository.Resolver
	Rebaser      autorebase.Rebaser
	Events       record.EventRecorder
	// Now is the clock; nil means time.Now.
	Now func() time.Time
}

// +kubebuilder:rbac:groups=factory.ai-dlc.io,resources=workitems,verbs=get;list;watch;patch
// +kubebuilder:rbac:groups=factory.ai-dlc.io,resources=approvals;outboxmessages,verbs=get;list;watch

// Reconcile decides and, when due, requests the re-review.
func (r *AutoRebaseReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var item factoryv1.WorkItem
	if err := r.Get(ctx, req.NamespacedName, &item); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	// Without a repository there is nothing to opt in; every other condition is Decide's.
	if len(item.Spec.RepositoryRefs) == 0 {
		return ctrl.Result{}, nil
	}
	facts := autorebase.Facts{Item: &item, Enabled: true, Now: r.now()}
	for _, ref := range item.Spec.RepositoryRefs {
		repo, err := r.Repositories.Resolve(ctx, ref.Name)
		if err != nil {
			// A repository that cannot be resolved does not opt in; the manual re-review stays available.
			facts.Enabled = false
			break
		}
		facts.Enabled = facts.Enabled && repo.AutoRebase
		if repo.AutoRebaseSettle > facts.Settle {
			facts.Settle = repo.AutoRebaseSettle
		}
	}
	if !facts.Enabled {
		return ctrl.Result{}, nil
	}
	var msgs factoryv1.OutboxMessageList
	if err := r.List(ctx, &msgs, client.InNamespace(item.Namespace)); err != nil {
		return ctrl.Result{}, err
	}
	facts.InFlight, facts.Posted = itemstate.Publications(&item, msgs.Items)
	var approvals factoryv1.ApprovalList
	if err := r.List(ctx, &approvals, client.InNamespace(item.Namespace)); err != nil {
		return ctrl.Result{}, err
	}
	facts.Approved = itemstate.ApprovedVerdict(&item, approvals.Items)
	d := autorebase.Decide(facts)
	if !d.Act {
		return ctrl.Result{RequeueAfter: d.Wait}, nil
	}
	head := item.Spec.Upstream.Revision
	reason := autorebase.Reason(head)
	if err := r.Rebaser.RebaseTo(ctx, item.Namespace, item.Name, head, autorebase.RestartID(head), reason); err != nil {
		if errors.Is(err, ui.ErrUpstream) {
			// A failed source fetch (ADR-0186 §2) is not a head that moved: retry with the controller's exponential
			// backoff instead of polling the forge every 10s, and surface it on the item.
			if r.Events != nil {
				r.Events.Eventf(&item, corev1.EventTypeWarning, "AutoRebaseFailed", "re-review could not fetch the source: %v", err)
			}
			return ctrl.Result{}, err
		}
		// A refusal (the head moved again, a publication started, a concurrent change) is re-decided on the next event.
		logf.FromContext(ctx).Info("auto re-review not started", "item", item.Name, "reason", err.Error())
		return ctrl.Result{RequeueAfter: 10 * time.Second}, nil
	}
	if r.Events != nil {
		r.Events.Event(&item, corev1.EventTypeNormal, "AutoRebase", reason)
	}
	return ctrl.Result{}, nil
}

func (r *AutoRebaseReconciler) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

// SetupWithManager reconciles on WorkItem spec changes (a sync recording a new upstream head is one).
func (r *AutoRebaseReconciler) SetupWithManager(mgr ctrl.Manager) error {
	if r.Repositories == nil || r.Rebaser == nil {
		return errors.New("auto-rebase reconciler: Repositories and Rebaser are required")
	}
	return ctrl.NewControllerManagedBy(mgr).
		For(&factoryv1.WorkItem{}, builder.WithPredicates(predicate.GenerationChangedPredicate{})).
		Named("workitem-autorebase").
		Complete(r)
}
