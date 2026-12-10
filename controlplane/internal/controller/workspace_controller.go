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
	"errors"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	factoryv1alpha1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/repository"
	"github.com/ron96g/beltwise/controlplane/internal/workspace"
)

// workspaceFinalizer is set on a Workspace so the controller can remove the materialized files when the resource is
// deleted (cascade from the WorkItem).
const workspaceFinalizer = "factory.ai-dlc.io/workspace-cleanup"

// WorkspaceReconciler prepares a Workspace's pinned code state through the workspace ports (AGENTS.md rule 1). It is
// level-triggered and idempotent: a Ready or Failed workspace does nothing further; the status is written only by this
// controller, through the status subresource (rule 5).
type WorkspaceReconciler struct {
	client.Client
	Scheme *runtime.Scheme
	// Resolver resolves a Repository definition to its source (port).
	Resolver repository.Resolver
	// Preparer materializes and removes the pinned commit (port).
	Preparer workspace.Preparer
}

// +kubebuilder:rbac:groups=factory.ai-dlc.io,resources=workspaces,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=factory.ai-dlc.io,resources=workspaces/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=factory.ai-dlc.io,resources=workspaces/finalizers,verbs=update
// +kubebuilder:rbac:groups=factory.ai-dlc.io,resources=repositories,verbs=get;list;watch

// Reconcile resolves the workspace's repository, materializes the pinned commit and records the result.
func (r *WorkspaceReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var ws factoryv1alpha1.Workspace
	if err := r.Get(ctx, req.NamespacedName, &ws); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	if !ws.DeletionTimestamp.IsZero() {
		return r.finalize(ctx, &ws)
	}

	if !controllerutil.ContainsFinalizer(&ws, workspaceFinalizer) {
		controllerutil.AddFinalizer(&ws, workspaceFinalizer)
		if err := r.Update(ctx, &ws); err != nil {
			return ctrl.Result{}, err
		}
	}

	// Terminal phases do not reconcile further; recover by deleting the WorkItem (ADR-0021).
	switch ws.Status.Phase {
	case factoryv1alpha1.WorkspaceReady, factoryv1alpha1.WorkspaceFailed:
		return ctrl.Result{}, nil
	}

	if r.Resolver == nil || r.Preparer == nil {
		return r.setFailed(ctx, &ws, errors.New("workspace reconciler is not wired with a resolver and a preparer"))
	}

	repo, err := r.Resolver.Resolve(ctx, ws.Spec.RepositoryRef.Name)
	if err != nil {
		return r.setFailed(ctx, &ws, err)
	}

	// Make progress visible before the (possibly slow) preparation.
	if ws.Status.Phase != factoryv1alpha1.WorkspacePreparing {
		ws.Status.Phase = factoryv1alpha1.WorkspacePreparing
		ws.Status.Message = "preparing the code state"
		ws.Status.ObservedGeneration = ws.Generation
		meta.SetStatusCondition(&ws.Status.Conditions, metav1.Condition{
			Type:               "Ready",
			Status:             metav1.ConditionUnknown,
			Reason:             "Preparing",
			Message:            "preparing the code state",
			ObservedGeneration: ws.Generation,
		})
		if err := r.Status().Update(ctx, &ws); err != nil {
			return ctrl.Result{}, err
		}
	}

	prepared, err := r.Preparer.Prepare(ctx, workspace.Request{
		Namespace:  ws.Namespace,
		WorkItem:   ws.Spec.WorkItemRef.Name,
		Repository: repo,
		BaseRef:    ws.Spec.BaseRef,
	})
	if err != nil {
		return r.setFailed(ctx, &ws, err)
	}

	ws.Status.Phase = factoryv1alpha1.WorkspaceReady
	ws.Status.Path = prepared.Path
	ws.Status.BaseCommit = prepared.BaseCommit
	ws.Status.HeadCommit = prepared.HeadCommit
	ws.Status.Message = ""
	ws.Status.ObservedGeneration = ws.Generation
	meta.SetStatusCondition(&ws.Status.Conditions, metav1.Condition{
		Type:               "Ready",
		Status:             metav1.ConditionTrue,
		Reason:             "Prepared",
		Message:            "code state pinned at " + prepared.BaseCommit,
		ObservedGeneration: ws.Generation,
	})
	if err := r.Status().Update(ctx, &ws); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{}, nil
}

// finalize removes the materialized files and then the finalizer.
func (r *WorkspaceReconciler) finalize(ctx context.Context, ws *factoryv1alpha1.Workspace) (ctrl.Result, error) {
	if !controllerutil.ContainsFinalizer(ws, workspaceFinalizer) {
		return ctrl.Result{}, nil
	}
	if ws.Status.Path != "" && r.Preparer != nil {
		if err := r.Preparer.Remove(ctx, ws.Status.Path); err != nil {
			return ctrl.Result{}, err
		}
	}
	controllerutil.RemoveFinalizer(ws, workspaceFinalizer)
	if err := r.Update(ctx, ws); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	return ctrl.Result{}, nil
}

func (r *WorkspaceReconciler) setFailed(ctx context.Context, ws *factoryv1alpha1.Workspace, err error) (ctrl.Result, error) {
	logf.FromContext(ctx).Error(err, "workspace preparation failed", "workspace", ws.Name)
	ws.Status.Phase = factoryv1alpha1.WorkspaceFailed
	ws.Status.Message = err.Error()
	ws.Status.ObservedGeneration = ws.Generation
	meta.SetStatusCondition(&ws.Status.Conditions, metav1.Condition{
		Type:               "Ready",
		Status:             metav1.ConditionFalse,
		Reason:             "PreparationFailed",
		Message:            err.Error(),
		ObservedGeneration: ws.Generation,
	})
	if uerr := r.Status().Update(ctx, ws); uerr != nil {
		return ctrl.Result{}, uerr
	}
	return ctrl.Result{}, nil
}

// SetupWithManager sets up the controller with the Manager.
func (r *WorkspaceReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&factoryv1alpha1.Workspace{}).
		Named("workspace").
		Complete(r)
}
