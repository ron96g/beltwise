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

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1alpha1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
)

// FeedbackReconciler records that a Feedback note is available. A note is complete at creation (the console writes it),
// so this reconciler does no work beyond confirming it is observed: it sets a single Ready condition and never mutates
// spec. Level-triggered and idempotent (AGENTS.md rule 6): it writes status only when the condition is not already set.
type FeedbackReconciler struct {
	client.Client
	Scheme *runtime.Scheme
}

// +kubebuilder:rbac:groups=factory.ai-dlc.io,resources=feedbacks,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=factory.ai-dlc.io,resources=feedbacks/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=factory.ai-dlc.io,resources=feedbacks/finalizers,verbs=update

// Reconcile confirms a Feedback note is recorded and readable by setting its Ready condition.
func (r *FeedbackReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var feedback factoryv1alpha1.Feedback
	if err := r.Get(ctx, req.NamespacedName, &feedback); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	if feedback.Status.ObservedGeneration == feedback.Generation {
		if c := meta.FindStatusCondition(feedback.Status.Conditions, "Ready"); c != nil && c.Status == metav1.ConditionTrue {
			return ctrl.Result{}, nil
		}
	}

	feedback.Status.ObservedGeneration = feedback.Generation
	setReadyCondition(&feedback.Status.Conditions, feedback.Generation, metav1.ConditionTrue, "Recorded",
		"feedback on artifact "+feedback.Spec.TargetRef.Name+" is recorded")
	if err := r.Status().Update(ctx, &feedback); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{}, nil
}

// SetupWithManager sets up the controller with the Manager.
func (r *FeedbackReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&factoryv1alpha1.Feedback{}).
		Named("feedback").
		Complete(r)
}
