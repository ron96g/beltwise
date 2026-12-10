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

	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
)

// ClarificationReconciler mirrors a human's answers into the Clarification's status: humans write spec.answers,
// controllers write status (AGENTS.md rule 5).
type ClarificationReconciler struct {
	client.Client
	Scheme *runtime.Scheme
}

// +kubebuilder:rbac:groups=factory.ai-dlc.io,resources=clarifications,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=factory.ai-dlc.io,resources=clarifications/status,verbs=get;update;patch

// Reconcile keeps status.phase in step with the answers.
func (r *ClarificationReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var clarification factoryv1.Clarification
	if err := r.Get(ctx, req.NamespacedName, &clarification); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	phase := "Open"
	if len(clarification.Spec.Questions) > 0 && len(clarification.Spec.Answers) >= len(clarification.Spec.Questions) {
		phase = "Answered"
	}
	if clarification.Status.Phase == phase {
		return ctrl.Result{}, nil
	}
	clarification.Status.Phase = phase
	return ctrl.Result{}, r.Status().Update(ctx, &clarification)
}

// SetupWithManager sets up the controller with the Manager.
func (r *ClarificationReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&factoryv1.Clarification{}).
		Named("clarification").
		Complete(r)
}
