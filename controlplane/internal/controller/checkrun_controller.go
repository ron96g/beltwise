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
	"fmt"
	"io"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	factoryv1alpha1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/backend"
	"github.com/ron96g/beltwise/controlplane/internal/checks"
	"github.com/ron96g/beltwise/controlplane/internal/repository"
	runtimepkg "github.com/ron96g/beltwise/controlplane/internal/runtime"
	"github.com/ron96g/beltwise/controlplane/internal/sandboxprofile"
	"github.com/ron96g/beltwise/controlplane/internal/scope"
	"github.com/ron96g/beltwise/controlplane/internal/transcript"
)

// CheckRunReconciler executes a CheckRun: it resolves the named check from the Repository definition and runs its
// command against the candidate commit through the checks port (AGENTS.md rule 1). It is level-triggered and
// idempotent: Succeeded and Failed are terminal, and the status is written only by this controller, through the status
// subresource (rule 5).
type CheckRunReconciler struct {
	client.Client
	Scheme *runtime.Scheme
	// Resolver resolves a Repository definition to its declared checks (port).
	Resolver repository.Resolver
	// SandboxProfiles resolves the SandboxProfile named by the repository's `sandboxRef`, so the check runs with the
	// repository's toolchain environment (ADR-0126). Optional: nil applies no profile env.
	SandboxProfiles sandboxprofile.Resolver
	// Executor runs one check against the candidate commit in an isolated sandbox (port).
	Executor checks.Executor
	// Scope narrows a scoped check to the modules its change affects (ADR-0155). Optional: nil runs every check in full.
	Scope ScopeResolver
	// Logs records a running check's output as it is produced, under CheckLogKey (ADR-0152). Optional.
	Logs transcript.Writer
	// Events records Warnings (a check pod that cannot be reclaimed yet). Optional.
	Events record.EventRecorder
}

// checkPollInterval is how often a Poller's check is observed again while it runs.
const checkPollInterval = 2 * time.Second

// maxLiveLog bounds a check's live log; output past it is dropped with one marker (the evidence keeps its own bound).
const maxLiveLog = 1 << 20

// liveLog appends a running check's output, redacted, to the log store (ADR-0152).
type liveLog struct {
	ctx     context.Context
	w       transcript.Writer
	key     string
	written int
	capped  bool
}

func (l *liveLog) Write(p []byte) (int, error) {
	if l.capped {
		return len(p), nil
	}
	chunk := string(p)
	if l.written+len(chunk) > maxLiveLog {
		chunk = chunk[:maxLiveLog-l.written] + "\n[live log truncated; the evidence has the end]\n"
		l.capped = true
	}
	l.written += len(chunk)
	_ = l.w.Observe(l.ctx, l.key, "log", redact(chunk))
	return len(p), nil
}

// +kubebuilder:rbac:groups=factory.ai-dlc.io,resources=checkruns,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=factory.ai-dlc.io,resources=checkruns/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=factory.ai-dlc.io,resources=checkruns/finalizers,verbs=update
// +kubebuilder:rbac:groups=factory.ai-dlc.io,resources=repositories,verbs=get;list;watch
// +kubebuilder:rbac:groups=factory.ai-dlc.io,resources=sandboxprofiles,verbs=get;list;watch

// Reconcile resolves the check's command, executes it against the candidate commit and records the result and evidence.
func (r *CheckRunReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var cr factoryv1alpha1.CheckRun
	if err := r.Get(ctx, req.NamespacedName, &cr); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	// An executor with durable per-check state (a check pod) frees it when the CheckRun is deleted, through a finalizer:
	// owner references cannot reach the run namespace (ADR-0187 §6, Resolved question 9).
	if reclaimer, ok := r.Executor.(checks.Reclaimer); ok {
		if !cr.DeletionTimestamp.IsZero() {
			if controllerutil.ContainsFinalizer(&cr, checkCleanupFinalizer) {
				if err := reclaimer.ReclaimCheck(ctx, cr.Name); err != nil {
					if r.Events != nil {
						r.Events.Eventf(&cr, corev1.EventTypeWarning, "ReclaimFailed", "could not remove the check's pod yet: %v", err)
					}
					return ctrl.Result{}, err
				}
				controllerutil.RemoveFinalizer(&cr, checkCleanupFinalizer)
				return ctrl.Result{}, r.Update(ctx, &cr)
			}
			return ctrl.Result{}, nil
		}
		if !controllerutil.ContainsFinalizer(&cr, checkCleanupFinalizer) {
			controllerutil.AddFinalizer(&cr, checkCleanupFinalizer)
			if err := r.Update(ctx, &cr); err != nil {
				return ctrl.Result{}, err
			}
		}
	}

	// Terminal phases do not reconcile further.
	switch cr.Status.Phase {
	case factoryv1alpha1.CheckRunSucceeded, factoryv1alpha1.CheckRunFailed:
		return ctrl.Result{}, nil
	}

	if r.Resolver == nil || r.Executor == nil {
		return r.setFailed(ctx, &cr, errors.New("checkrun reconciler is not wired with a resolver and an executor"))
	}

	repo, err := r.Resolver.Resolve(ctx, cr.Spec.RepositoryRef.Name)
	if err != nil {
		return r.setFailed(ctx, &cr, fmt.Errorf("resolve repository %q: %w", cr.Spec.RepositoryRef.Name, err))
	}
	check, ok := repo.Checks[cr.Spec.Check]
	if !ok {
		return r.setFailed(ctx, &cr, fmt.Errorf("repository %q declares no check %q", cr.Spec.RepositoryRef.Name, cr.Spec.Check))
	}

	// Make progress visible before the (possibly slow) execution. A resync while Running re-executes the check: that is
	// safe because checks are side-effect-free (ADR-0061) and the checkout is throwaway, so re-running cannot corrupt
	// the candidate or change the evidence's meaning.
	if cr.Status.Phase != factoryv1alpha1.CheckRunRunning {
		cr.Status.Phase = factoryv1alpha1.CheckRunRunning
		cr.Status.Message = "running the check"
		cr.Status.ObservedGeneration = cr.Generation
		setReadyCondition(&cr.Status.Conditions, cr.Generation, metav1.ConditionUnknown, "Running", "running the check")
		if err := r.Status().Update(ctx, &cr); err != nil {
			return ctrl.Result{}, err
		}
	}

	timeout := cr.Spec.TimeoutSeconds
	if timeout == 0 && check.TimeoutMs > 0 {
		timeout = int32((check.TimeoutMs + 999) / 1000)
	}
	// Resolve the repository's `sandboxRef` profile so the check runs with the same toolchain environment the
	// repository's agents get (ADR-0126). A declared profile that cannot be resolved fails the check rather than
	// silently running it without the toolchain.
	profile, err := r.checkProfile(ctx, repo)
	if err != nil {
		return r.setFailed(ctx, &cr, err)
	}
	// The module scope (ADR-0155): a scoped check runs on the modules its change affects, or not at all when nothing it
	// builds changed (recorded as passed, not applicable); anything unclear is full.
	command, env, notes := check.Command, profile.Env, []string(nil)
	if check.Scoped {
		sc := r.checkScope(ctx, &cr, repo)
		cr.Status.Scope = &factoryv1alpha1.CheckScope{Mode: string(sc.Mode), Modules: sc.Names(), Reason: sc.Reason}
		if sc.Mode == scope.None {
			return r.notApplicable(ctx, &cr, sc)
		}
		// Record the scope before the (possibly slow) run, so the console shows what is running (ADR-0152/0155).
		if err := r.Status().Update(ctx, &cr); err != nil {
			return ctrl.Result{}, err
		}
		env = withScope(env, sc)
		notes = append(notes, sc.Header())
		if sc.Mode != scope.Full && check.ScopedCommand != "" {
			command = check.ScopedCommand
		}
	}
	request := checks.Request{
		Name:           cr.Name,
		UID:            string(cr.UID),
		Namespace:      cr.Namespace,
		Commit:         cr.Spec.Commit,
		Command:        command,
		TimeoutSeconds: timeout,
		Env:            env,
		Profile:        withProfileEnv(profile, env),
		Notes:          notes,
		Live:           r.live(ctx, cr.Name),
	}
	var result checks.Result
	if poller, ok := r.Executor.(checks.Poller); ok {
		// A pod-backed check is observed and requeued, never waited for in this worker (ADR-0187 §6).
		var done bool
		result, done, err = poller.Poll(ctx, request)
		if err == nil && !done {
			return ctrl.Result{RequeueAfter: checkPollInterval}, nil
		}
	} else {
		result, err = r.Executor.Execute(ctx, request)
	}
	if errors.Is(err, runtimepkg.ErrTransient) {
		// The backend could not observe or start the check right now (an API outage): back off and retry; the
		// executor reattaches to its pod, so nothing runs twice.
		return ctrl.Result{}, err
	}
	if err != nil {
		// The command never ran (e.g. the commit is not in any mirror): a failure, distinguished by its message.
		return r.setFailed(ctx, &cr, fmt.Errorf("could not execute check %q: %w", cr.Spec.Check, err))
	}

	verdict := factoryv1alpha1.CheckPass
	phase := factoryv1alpha1.CheckRunSucceeded
	reason := "Passed"
	message := "check passed"
	if !result.Passed {
		verdict = factoryv1alpha1.CheckFail
		phase = factoryv1alpha1.CheckRunFailed
		reason = "Failed"
		message = "check failed"
		// A tool the profile declares but could not provide is the likely cause; say so on the CheckRun (ADR-0154).
		cr.Status.FailureClass = factoryv1alpha1.FailureClassCheck
		if result.ToolFailure != "" {
			message = "check failed; " + result.ToolFailure
			// A declared tool could not be provided: the agent cannot fix that (ADR-0156).
			cr.Status.FailureClass = factoryv1alpha1.FailureClassInfrastructure
		}
	}
	if result.IsolationClass != "" {
		cr.Status.Isolation = &factoryv1alpha1.IsolationStatus{Class: result.IsolationClass, RuntimeClass: result.RuntimeClass,
			CanaryExempt: result.CanaryExempt}
	}
	cr.Status.Phase = phase
	cr.Status.Result = verdict
	cr.Status.Evidence = &factoryv1alpha1.CheckEvidence{Result: verdict, ExitCode: result.ExitCode, Log: result.Log}
	cr.Status.Message = message
	cr.Status.ObservedGeneration = cr.Generation
	condition := metav1.ConditionTrue
	if !result.Passed {
		condition = metav1.ConditionFalse
	}
	setReadyCondition(&cr.Status.Conditions, cr.Generation, condition, reason, message)
	if err := r.Status().Update(ctx, &cr); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{}, nil
}

// checkProfile resolves the repository's `sandboxRef` profile into the sandbox settings a check runs with: its env, its
// caches and its network (ADR-0126, ADR-0151). No profile → zero settings (no network, no caches).
func (r *CheckRunReconciler) checkProfile(ctx context.Context, repo repository.Repository) (backend.Profile, error) {
	if r.SandboxProfiles == nil || repo.SandboxRef == "" {
		return backend.Profile{}, nil
	}
	sp, err := r.SandboxProfiles.Resolve(ctx, repo.SandboxRef)
	if err != nil {
		return backend.Profile{}, fmt.Errorf("resolve sandbox profile %q declared by repository %q: %w", repo.SandboxRef, repo.Name, err)
	}
	return ProfileSettings(sp), nil
}

// ProfileSettings maps a resolved SandboxProfile to the bwrap sandbox's profile settings (shared by checks and runs).
func ProfileSettings(sp sandboxprofile.SandboxProfile) backend.Profile {
	p := backend.Profile{Name: sp.Name, Image: sp.Image, NetworkMode: sp.Network.Mode, AcceptWeakerIsolation: sp.AcceptWeakerIsolation,
		NetworkAllow: append([]string(nil), sp.Network.Allow...), IsolationClass: sp.Isolation.Class, RuntimeClassName: sp.Isolation.RuntimeClassName}
	if len(sp.Env) > 0 {
		p.Env = make(map[string]string, len(sp.Env))
		for k, v := range sp.Env {
			p.Env[k] = v
		}
	}
	for _, c := range sp.Caches {
		p.Caches = append(p.Caches, backend.Cache{Name: c.Name, Env: c.Env})
	}
	for _, t := range sp.Tools {
		p.Tools = append(p.Tools, backend.Tool{Name: t.Name, Provides: t.Provides, Type: t.ViaType, With: t.With})
	}
	return p
}

// setFailed records a check that could not run: the phase is Failed but the result is left unset, so the message
// distinguishes "could not execute" from "the command ran and failed".
func (r *CheckRunReconciler) setFailed(ctx context.Context, cr *factoryv1alpha1.CheckRun, err error) (ctrl.Result, error) {
	logf.FromContext(ctx).Error(err, "check could not run", "checkrun", cr.Name)
	cr.Status.Phase = factoryv1alpha1.CheckRunFailed
	// The command never ran (no sandbox, no commit, no such check): not the agent's to fix (ADR-0156).
	cr.Status.FailureClass = factoryv1alpha1.FailureClassInfrastructure
	cr.Status.Message = err.Error()
	cr.Status.ObservedGeneration = cr.Generation
	setReadyCondition(&cr.Status.Conditions, cr.Generation, metav1.ConditionFalse, "Failed", err.Error())
	if uerr := r.Status().Update(ctx, cr); uerr != nil {
		return ctrl.Result{}, uerr
	}
	return ctrl.Result{}, nil
}

// checkCleanupFinalizer keeps a CheckRun until the executor has removed its pod (ADR-0187 §6).
const checkCleanupFinalizer = "factory.ai-dlc.io/check-cleanup"

// SetupWithManager sets up the controller with the Manager.
func (r *CheckRunReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&factoryv1alpha1.CheckRun{}).
		Named("checkrun").
		Complete(r)
}

// live is the writer a running check's output goes to (nil without a log store).
func (r *CheckRunReconciler) live(ctx context.Context, name string) io.Writer {
	if r.Logs == nil {
		return nil
	}
	return &liveLog{ctx: ctx, w: r.Logs, key: transcript.CheckLogKey(name)}
}

// ScopeResolver resolves a check's module scope for base..head (ADR-0155).
type ScopeResolver interface {
	Resolve(ctx context.Context, base, head string, p scope.Policy) scope.Result
}

// checkScope is the scope of a scoped check: the changed modules against the item's pinned base (its workspace's base
// commit), under the repository's policy. Dependents are never added; they are the change request's CI's job
// (ADR-0206). verification.minScope: full still widens every check except a Unit's readiness (scopeTier changed), so
// a repository can keep full evidence before its gates while Units stay fast.
func (r *CheckRunReconciler) checkScope(ctx context.Context, cr *factoryv1alpha1.CheckRun, repo repository.Repository) scope.Result {
	if cr.Spec.ScopeTier != "changed" && repo.MinScope == "full" {
		return scope.Result{Mode: scope.Full, Reason: "the repository's verification minScope is full"}
	}
	if r.Scope == nil {
		return scope.Result{Mode: scope.Full, Reason: "module scoping is not configured"}
	}
	var list factoryv1alpha1.WorkspaceList
	if err := r.List(ctx, &list, client.InNamespace(cr.Namespace)); err != nil {
		return scope.Result{Mode: scope.Full, Reason: "could not read the workspace: " + err.Error()}
	}
	base := ""
	for _, ws := range list.Items {
		if ws.Spec.WorkItemRef.Name == cr.Spec.WorkItemRef.Name && ws.Spec.RepositoryRef.Name == cr.Spec.RepositoryRef.Name {
			base = ws.Status.BaseCommit
		}
	}
	ms := repo.ModuleScope
	return r.Scope.Resolve(ctx, base, cr.Spec.Commit, scope.PolicyOf(ms.Type, ms.SharedPaths, ms.NonBuildPaths, ms.ExtraNonBuildPaths))
}

// withScope adds the scope's env for a scoped check: FACTORY_SCOPE and, for a narrowed scope, the module names/paths.
func withScope(env map[string]string, sc scope.Result) map[string]string {
	out := map[string]string{}
	for k, v := range env {
		out[k] = v
	}
	out["FACTORY_SCOPE"] = string(sc.Mode)
	out["FACTORY_MODULES"] = strings.Join(sc.Names(), " ")
	out["FACTORY_MODULE_PATHS"] = strings.Join(sc.Paths(), " ")
	return out
}

func withProfileEnv(p backend.Profile, env map[string]string) backend.Profile {
	p.Env = env
	return p
}

// notApplicable records a scoped check whose change touches nothing it builds: passed, not run, with the reason. It
// must not block readiness — there is nothing for it to verify (ADR-0155).
func (r *CheckRunReconciler) notApplicable(ctx context.Context, cr *factoryv1alpha1.CheckRun, sc scope.Result) (ctrl.Result, error) {
	msg := "not applicable: " + sc.Reason
	cr.Status.Phase = factoryv1alpha1.CheckRunSucceeded
	cr.Status.Result = factoryv1alpha1.CheckPass
	cr.Status.Evidence = &factoryv1alpha1.CheckEvidence{Result: factoryv1alpha1.CheckPass, ExitCode: 0, Log: sc.Header() + "\nnot run: " + sc.Reason}
	cr.Status.Message = msg
	cr.Status.ObservedGeneration = cr.Generation
	setReadyCondition(&cr.Status.Conditions, cr.Generation, metav1.ConditionTrue, "NotApplicable", msg)
	if err := r.Status().Update(ctx, cr); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{}, nil
}
