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
	"fmt"
	"time"

	redactpkg "github.com/ron96g/beltwise/controlplane/internal/redact"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/utils/clock"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	factoryv1alpha1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/outbox"
)

// Delivery retry policy (ADR-0104 §2): exponential backoff from 1s·2^attempts up to 15m, and a hard attempt cap
// after which the message is terminal.
const (
	maxDeliveryAttempts = 8
	baseDeliveryBackoff = time.Second
	maxDeliveryBackoff  = 15 * time.Minute
)

// redact masks secret-looking material, so a stored lastError never carries a secret (AGENTS.md rule 16).
func redact(s string) string { return redactpkg.String(s) }

// OutboxMessageReconciler delivers an OutboxMessage through the handler registered for its action (AGENTS.md rule 4/7).
// It is level-triggered and idempotent: Delivered and Failed are terminal, and the status is written only by this
// controller, through the status subresource (rule 5). Delivery is at-least-once with a deterministic key, retried
// with exponential backoff and recorded (attempts, lastError, nextAttemptAt).
type OutboxMessageReconciler struct {
	client.Client
	Scheme *runtime.Scheme
	// Handlers resolves the handler for a message's action (port). The core never switches on an action string.
	Handlers *outbox.Registry
	// Clock reports the current time; nil means clock.RealClock{} (k8s.io/utils/clock).
	Clock clock.Clock
}

// +kubebuilder:rbac:groups=factory.ai-dlc.io,resources=outboxmessages,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=factory.ai-dlc.io,resources=outboxmessages/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=factory.ai-dlc.io,resources=outboxmessages/finalizers,verbs=update

// Reconcile delivers the message once (or records a retryable failure).
func (r *OutboxMessageReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var msg factoryv1alpha1.OutboxMessage
	if err := r.Get(ctx, req.NamespacedName, &msg); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	// Terminal phases are final: a delivered or failed message never reconciles again.
	switch msg.Status.Phase {
	case factoryv1alpha1.OutboxDelivered, factoryv1alpha1.OutboxFailed:
		return ctrl.Result{}, nil
	}

	// Backoff: if the next attempt is still in the future, wait until then (no busy loop).
	if msg.Status.NextAttemptAt != nil {
		if due := msg.Status.NextAttemptAt.Sub(r.now()); due > 0 {
			return ctrl.Result{RequeueAfter: due}, nil
		}
	}

	attempts := msg.Status.Attempts + 1
	delivery := outbox.Delivery{
		Namespace:  msg.Namespace,
		ExternalID: msg.Spec.ExternalID,
		Action:     msg.Spec.Action,
		Payload:    msg.Spec.Payload.Raw,
	}
	if msg.Spec.SourceRef != nil {
		delivery.SourceRef = msg.Spec.SourceRef.Name
	}
	for _, o := range msg.OwnerReferences {
		if o.Controller != nil && *o.Controller {
			delivery.Owner = o.Name
		}
	}

	// A missing handler is a retryable configuration error, never a panic.
	handler, ok := r.handler(msg.Spec.Action)
	if !ok {
		return r.retry(ctx, &msg, attempts, fmt.Errorf("no outbox handler for action %q", msg.Spec.Action))
	}

	// Make the in-flight delivery visible before the handler runs: a crash mid-delivery leaves the message Delivering
	// (not terminal), so a resync re-delivers it. nextAttemptAt is cleared so the re-delivery is not gated by backoff.
	msg.Status.Phase = factoryv1alpha1.OutboxDelivering
	msg.Status.Attempts = attempts
	msg.Status.NextAttemptAt = nil
	msg.Status.Message = "delivering"
	msg.Status.ObservedGeneration = msg.Generation
	setReadyCondition(&msg.Status.Conditions, msg.Generation, metav1.ConditionUnknown, "Delivering", "delivering")
	if err := r.Status().Update(ctx, &msg); err != nil {
		return ctrl.Result{}, err
	}

	result, err := handler.Deliver(ctx, delivery)
	if err != nil {
		return r.retry(ctx, &msg, attempts, err)
	}

	msg.Status.Phase = factoryv1alpha1.OutboxDelivered
	msg.Status.Attempts = attempts
	msg.Status.LastError = ""
	msg.Status.NextAttemptAt = nil
	msg.Status.Message = "delivered"
	if len(result) > 0 {
		msg.Status.Result = &runtime.RawExtension{Raw: result}
	}
	msg.Status.ObservedGeneration = msg.Generation
	setReadyCondition(&msg.Status.Conditions, msg.Generation, metav1.ConditionTrue, "Delivered", "delivered")
	if err := r.Status().Update(ctx, &msg); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{}, nil
}

// retry records a failed attempt: it stays Pending with backoff until the attempt cap, then becomes Failed.
func (r *OutboxMessageReconciler) retry(ctx context.Context, msg *factoryv1alpha1.OutboxMessage, attempts int32, cause error) (ctrl.Result, error) {
	logf.FromContext(ctx).Error(cause, "outbox delivery failed",
		"outboxmessage", msg.Name, "action", msg.Spec.Action, "attempt", attempts)

	msg.Status.Attempts = attempts
	msg.Status.LastError = redact(cause.Error())
	msg.Status.ObservedGeneration = msg.Generation

	// A permanent error (ADR-0161 §7) can never succeed: the message fails at once, without backoff.
	if attempts >= maxDeliveryAttempts || outbox.IsPermanent(cause) {
		msg.Status.Phase = factoryv1alpha1.OutboxFailed
		msg.Status.NextAttemptAt = nil
		msg.Status.Message = fmt.Sprintf("delivery failed after %d attempts", attempts)
		if outbox.IsPermanent(cause) {
			msg.Status.Message = "delivery failed permanently: " + redact(cause.Error())
		}
		setReadyCondition(&msg.Status.Conditions, msg.Generation, metav1.ConditionFalse, "DeliveryFailed", redact(cause.Error()))
		if err := r.Status().Update(ctx, msg); err != nil {
			return ctrl.Result{}, err
		}
		return ctrl.Result{}, nil
	}

	delay := deliveryBackoff(attempts)
	next := metav1.NewTime(r.now().Add(delay))
	msg.Status.Phase = factoryv1alpha1.OutboxPending
	msg.Status.NextAttemptAt = &next
	msg.Status.Message = fmt.Sprintf("retrying delivery (attempt %d)", attempts)
	setReadyCondition(&msg.Status.Conditions, msg.Generation, metav1.ConditionUnknown, "DeliveryRetry", redact(cause.Error()))
	if err := r.Status().Update(ctx, msg); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{RequeueAfter: delay}, nil
}

// handler resolves the handler for an action, treating a nil registry as "no handler".
func (r *OutboxMessageReconciler) handler(action string) (outbox.Handler, bool) {
	if r.Handlers == nil {
		return nil, false
	}
	return r.Handlers.Get(action)
}

func (r *OutboxMessageReconciler) now() time.Time {
	if r.Clock != nil {
		return r.Clock.Now()
	}
	return clock.RealClock{}.Now()
}

// deliveryBackoff is 1s·2^attempts, capped at 15m.
func deliveryBackoff(attempts int32) time.Duration {
	d := baseDeliveryBackoff << uint(attempts)
	if d <= 0 || d > maxDeliveryBackoff {
		return maxDeliveryBackoff
	}
	return d
}

// SetupWithManager sets up the controller with the Manager.
func (r *OutboxMessageReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&factoryv1alpha1.OutboxMessage{}).
		Named("outbox").
		Complete(r)
}
