package controller

import (
	"context"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/source"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/discussion"
)

// DiscussionStates is what the Discussion controller reads: a session's state (ISP).
type DiscussionStates interface {
	State(key discussion.Key) discussion.State
}

// DiscussionReconciler projects a Discussion's warm session onto its status (ADR-0191 §2). It is the only writer of
// Discussion status; the session itself lives in the in-process manager, which wakes the controller on every change.
type DiscussionReconciler struct {
	client.Client
	Scheme   *runtime.Scheme
	Sessions DiscussionStates
	// Changes carries the manager's change notices (a channel source). Optional.
	Changes <-chan event.GenericEvent
}

// +kubebuilder:rbac:groups=factory.ai-dlc.io,resources=discussions,verbs=get;list;watch;create;update;patch
// +kubebuilder:rbac:groups=factory.ai-dlc.io,resources=discussions/status,verbs=get;update;patch

// Reconcile writes the session's phase, times and turn count. A discussion this process never opened (a restart, or a
// session it closed) reads Idle: the next turn starts a session again.
func (r *DiscussionReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var d factoryv1.Discussion
	if err := r.Get(ctx, req.NamespacedName, &d); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	st := r.Sessions.State(discussion.Key{Namespace: d.Namespace, Name: d.Name})
	next := d.Status
	if !st.Known {
		if next.Phase == factoryv1.DiscussionWarming || next.Phase == factoryv1.DiscussionReady || next.Phase == "" {
			next.Phase = factoryv1.DiscussionIdle
			if d.Status.Phase != "" {
				next.Message = "the session ended; the next turn starts a new one"
			}
		}
	} else {
		next.Phase = factoryv1.DiscussionPhase(st.Phase)
		next.Message = st.Message
		next.Turns = int32(st.Turns)
		next.StartedAt = stamp(st.StartedAt)
		next.LastTurnAt = stamp(st.LastTurnAt)
	}
	if !equalDiscussionStatus(d.Status, next) {
		d.Status = next
		if err := r.Status().Update(ctx, &d); err != nil {
			if apierrors.IsConflict(err) {
				return ctrl.Result{Requeue: true}, nil
			}
			return ctrl.Result{}, err
		}
	}
	// The manager notifies on every change; a warm-up is also polled, so a missed notice cannot leave it Warming.
	if next.Phase == factoryv1.DiscussionWarming {
		return ctrl.Result{RequeueAfter: 2 * time.Second}, nil
	}
	return ctrl.Result{}, nil
}

func stamp(t time.Time) *metav1.Time {
	if t.IsZero() {
		return nil
	}
	m := metav1.NewTime(t.Truncate(time.Second))
	return &m
}

func equalDiscussionStatus(a, b factoryv1.DiscussionStatus) bool {
	eq := func(x, y *metav1.Time) bool {
		if x == nil || y == nil {
			return x == y
		}
		return x.Equal(y)
	}
	return a.Phase == b.Phase && a.Message == b.Message && a.Turns == b.Turns && eq(a.StartedAt, b.StartedAt) && eq(a.LastTurnAt, b.LastTurnAt)
}

// SetupWithManager watches Discussions and the manager's change notices.
func (r *DiscussionReconciler) SetupWithManager(mgr ctrl.Manager) error {
	b := ctrl.NewControllerManagedBy(mgr).For(&factoryv1.Discussion{}).Named("discussion")
	if r.Changes != nil {
		b = b.WatchesRawSource(source.Channel(r.Changes, &handler.EnqueueRequestForObject{}))
	}
	return b.Complete(r)
}
