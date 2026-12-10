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

// ArtifactReconciler records that an Artifact is available. An artifact is immutable and complete at creation (the
// AgentRun controller writes it), so this reconciler does no work beyond confirming it is observed: it sets a single
// Ready condition and never mutates spec. Level-triggered and idempotent (AGENTS.md rule 6): it writes status only when
// the condition is not already set, so it never hot-loops.
type ArtifactReconciler struct {
	client.Client
	Scheme *runtime.Scheme
}

// +kubebuilder:rbac:groups=factory.ai-dlc.io,resources=artifacts,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=factory.ai-dlc.io,resources=artifacts/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=factory.ai-dlc.io,resources=artifacts/finalizers,verbs=update

// Reconcile confirms an immutable artifact is recorded and readable by setting its Ready condition.
func (r *ArtifactReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var artifact factoryv1alpha1.Artifact
	if err := r.Get(ctx, req.NamespacedName, &artifact); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	if artifact.Status.ObservedGeneration == artifact.Generation {
		if c := meta.FindStatusCondition(artifact.Status.Conditions, "Ready"); c != nil && c.Status == metav1.ConditionTrue {
			return ctrl.Result{}, nil
		}
	}

	artifact.Status.ObservedGeneration = artifact.Generation
	setReadyCondition(&artifact.Status.Conditions, artifact.Generation, metav1.ConditionTrue, "Recorded",
		"artifact "+artifact.Spec.Stage+"/"+artifact.Spec.ArtifactTypeRef.Name+" is recorded")
	if err := r.Status().Update(ctx, &artifact); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{}, nil
}

// SetupWithManager sets up the controller with the Manager.
func (r *ArtifactReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&factoryv1alpha1.Artifact{}).
		Named("artifact").
		Complete(r)
}
