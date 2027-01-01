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
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	factoryv1alpha1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/agent"
	"github.com/ron96g/beltwise/controlplane/internal/artifact"
	"github.com/ron96g/beltwise/controlplane/internal/artifacttype"
	"github.com/ron96g/beltwise/controlplane/internal/contentcheck"
	"github.com/ron96g/beltwise/controlplane/internal/decisions"
	"github.com/ron96g/beltwise/controlplane/internal/fanout"
	"github.com/ron96g/beltwise/controlplane/internal/ingest"
	"github.com/ron96g/beltwise/controlplane/internal/modelselect"
	"github.com/ron96g/beltwise/controlplane/internal/obligations"
	"github.com/ron96g/beltwise/controlplane/internal/repository"
	runtimepkg "github.com/ron96g/beltwise/controlplane/internal/runtime"
	"github.com/ron96g/beltwise/controlplane/internal/sandboxprofile"
	"github.com/ron96g/beltwise/controlplane/internal/skill"
	"github.com/ron96g/beltwise/controlplane/internal/source"
	"github.com/ron96g/beltwise/controlplane/internal/tokens"
	"github.com/ron96g/beltwise/controlplane/internal/transcript"
)

// AgentRunReconciler drives an AgentRun through the data plane: it ensures the item's session, starts the run once,
// polls for the result, ingests the exported commit and records the status. It depends on ports, never concrete
// backends (AGENTS.md rule 3). Correct on repeated runs (rule 6).
type AgentRunReconciler struct {
	client.Client
	Scheme *runtime.Scheme
	// Provider is the data-plane boundary (ADR-0099). The fake in internal/runtime is for tests only.
	Provider runtimepkg.Provider
	// Ingestor turns a run's exported bundle into a commit in a factory-owned mirror. Optional.
	Ingestor ingest.Ingestor
	// Changes summarizes what a run's export changed (counts and paths, no content; ADR-0153). Optional.
	Changes ChangeSummarizer
	// Mirror locates the factory-owned mirror that holds a candidate commit, so a later run of the item starts its
	// checkout from the item's current candidate rather than the pinned base (ADR-0127). Optional: a run with no
	// candidate never needs it.
	Mirror ingest.Locator
	// Recorder keeps the factory's observed and the runtime's reported transcript entries apart (ADR-0080 §8).
	Recorder transcript.Writer
	// Tokens issues the run-scoped token the data plane uses for the proxy and the tool surface (ADR-0080 §4).
	Tokens tokens.Issuer
	// ArtifactTypes resolves an ArtifactType so the run's reported artifacts are validated and typed (ADR-0113 §2/§3).
	ArtifactTypes artifacttype.Resolver
	// Repositories resolves the item's Repository definitions, so the session can resolve the repository's sandboxRef
	// (ADR-0116 §3).
	Repositories repository.Resolver
	// SandboxProfiles resolves the SandboxProfile named by a repository's sandboxRef, so the session carries the
	// resolved profile in the run job (ADR-0116 §3).
	SandboxProfiles sandboxprofile.Resolver
	// Agents resolves the Agent definition the run selects, so the run job carries its system prompt and tools
	// (ADR-0118 §8). Optional: nil leaves the run without a delivered agent (hand-made runs in tests).
	Agents agent.Resolver
	// Skills resolves the Skill definitions the run may load, so the run job carries them as OpenCode config
	// (ADR-0118 §8). Optional: nil leaves the run with no delivered skills.
	Skills skill.Resolver
	// Produced are the dependencies of the produced inputs (ADR-0157, ADR-0158); each is optional.
	Produced ProducedInputs
	// Outputs reads whether the run's declared outputs are recorded (ADR-0176 §3), uncached so an artifact published a
	// moment before the run ended is seen. Optional: nil uses the cached client.
	Outputs client.Reader
	// ModelPool and ModelSelector choose the run's concrete model once, before it starts (ADR-0181 §2). Optional: nil
	// leaves the model to the proxy's tier resolution.
	ModelPool     modelselect.Pool
	ModelSelector modelselect.Selector
	// Events records a ModelDiversityUnmet Warning (ADR-0181 §2). Optional.
	Events record.EventRecorder
}

// ProducedInputs groups what the input producers read.
type ProducedInputs struct {
	// Transcripts reads the transcript store: a check's live log (check-evidence, ADR-0157) and runs' observed tool
	// results (retrospective-evidence, ADR-0196).
	Transcripts transcript.Reader
	// Sources resolves an item's Source for the pr-context input (ADR-0158).
	Sources source.Resolver
	// PRContexts resolves the source type's pull-request-context capability (ADR-0158).
	PRContexts PRContextConnectors
	// Hosts resolves a manual item's pull request host (its repository remote, ADR-0161 §8).
	Hosts *source.RepositoryHosts
	// Comparers resolves the source type's revision comparison for a review's review-delta input (ADR-0172).
	Comparers RevisionComparers
}

// +kubebuilder:rbac:groups=factory.ai-dlc.io,resources=agentruns,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=factory.ai-dlc.io,resources=agentruns/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=factory.ai-dlc.io,resources=agentruns/finalizers,verbs=update
// +kubebuilder:rbac:groups=factory.ai-dlc.io,resources=artifacttypes,verbs=get;list;watch
// +kubebuilder:rbac:groups=factory.ai-dlc.io,resources=repositories,verbs=get;list;watch
// +kubebuilder:rbac:groups=factory.ai-dlc.io,resources=sandboxprofiles,verbs=get;list;watch
// +kubebuilder:rbac:groups=factory.ai-dlc.io,resources=modelproviders,verbs=get;list;watch
// +kubebuilder:rbac:groups=factory.ai-dlc.io,resources=agents,verbs=get;list;watch
// +kubebuilder:rbac:groups=factory.ai-dlc.io,resources=skills,verbs=get;list;watch
// +kubebuilder:rbac:groups=factory.ai-dlc.io,resources=artifacts,verbs=get;list;watch
// +kubebuilder:rbac:groups=factory.ai-dlc.io,resources=feedbacks,verbs=get;list;watch

// Reconcile ensures the session exists, starts the run once, polls it, and records the result.
func (r *AgentRunReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var run factoryv1alpha1.AgentRun
	if err := r.Get(ctx, req.NamespacedName, &run); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	// A backend that keeps per-run state reclaims it when the run is deleted (ADR-0133 §8), through a finalizer so the
	// session directory never outlives the AgentRun (a re-created run of the same name starts clean).
	if reclaimer, ok := r.Provider.(runtimepkg.RunReclaimer); ok {
		if !run.DeletionTimestamp.IsZero() {
			if controllerutil.ContainsFinalizer(&run, runSessionFinalizer) {
				if err := reclaimer.ReclaimRun(ctx, run.Namespace, run.Spec.WorkItemRef.Name, run.Name); err != nil {
					return ctrl.Result{}, err
				}
				r.revoke(run.Name)
				controllerutil.RemoveFinalizer(&run, runSessionFinalizer)
				return ctrl.Result{}, r.Update(ctx, &run)
			}
			return ctrl.Result{}, nil
		}
		if !controllerutil.ContainsFinalizer(&run, runSessionFinalizer) {
			controllerutil.AddFinalizer(&run, runSessionFinalizer)
			if err := r.Update(ctx, &run); err != nil {
				return ctrl.Result{}, err
			}
		}
	}

	// Terminal phases do not reconcile further.
	switch run.Status.Phase {
	case factoryv1alpha1.RunSucceeded, factoryv1alpha1.RunFailed:
		return ctrl.Result{}, nil
	}

	// A restart superseded a run that never started: it must not start (ADR-0133 §1).
	if run.Status.Phase == "" && factoryv1alpha1.IsSuperseded(run.Labels) {
		return r.setPhase(ctx, &run, factoryv1alpha1.RunFailed, "Superseded", "a restart superseded this run before it started")
	}

	// Resolve the item's sandbox profile before provisioning the session: a repository that declares a `sandboxRef`
	// the control plane cannot resolve must fail the run, never silently fall back to the data plane's default and
	// weaken the sandbox (ADR-0116 §3).
	profile, err := r.sandboxProfile(ctx, &run)
	if err != nil {
		return r.fail(ctx, &run, "SandboxProfileFailed", err)
	}

	// The session and the run are deterministic per item/name, so Create/StartRun are idempotent and safe on every
	// reconcile — which is exactly what a control-plane restart relies on (AC-M1-5).
	session, err := r.Provider.Create(ctx, runtimepkg.SessionSpec{
		Namespace: run.Namespace,
		WorkItem:  run.Spec.WorkItemRef.Name,
		Seeds:     seeds(run.Spec.Seeds),
		Profile:   profile,
	})
	if err != nil {
		return r.fail(ctx, &run, "SessionFailed", err)
	}

	secrets, err := r.secretsFor(&run)
	if err != nil {
		return r.fail(ctx, &run, "TokenFailed", err)
	}
	// Resolve the agent, its skills and the stage's inputs before the run starts: a run whose agent cannot be resolved
	// must fail rather than start with an empty system prompt (ADR-0118 §8).
	delivery, err := r.delivery(ctx, &run)
	if err != nil {
		return r.fail(ctx, &run, "AgentFailed", err)
	}
	// A declared input the item has not produced is recorded on the run, never silently assumed (ADR-0121 §3): the run
	// proceeds without it, but the fact is visible on the run's status.
	if err := r.recordMissingInputs(ctx, &run, delivery.MissingInputs); err != nil {
		return ctrl.Result{}, err
	}
	// The run's model is chosen once, before it starts, and stored on the run so a restart keeps it (ADR-0181 §2).
	if err := r.chooseModel(ctx, &run, delivery.Model); err != nil {
		return ctrl.Result{}, err
	}
	// A run whose checkout starts from the item's candidate (a later review/verify/re-implement) resolves the mirror
	// that holds that commit here; a run it cannot resolve fails rather than silently reviewing the pinned base.
	runJob, err := r.runSpec(ctx, &run, delivery)
	if err != nil {
		return r.fail(ctx, &run, "CandidateFailed", err)
	}
	handle, err := session.StartRun(ctx, runJob, secrets)
	if errors.Is(err, runtimepkg.ErrTransient) {
		if r.Events != nil {
			r.Events.Eventf(&run, corev1.EventTypeWarning, "BackendUnavailable", "could not start or reattach the run: %v", err)
		}
		return ctrl.Result{}, err
	}
	if errors.Is(err, runtimepkg.ErrInfrastructure) {
		// The platform refused the run's sandbox (an isolation class the cluster cannot serve): never downgraded.
		return r.fail(ctx, &run, "InfrastructureFailure", err)
	}
	if err != nil {
		return r.fail(ctx, &run, "RunFailed", err)
	}
	// A restart superseded a run still in flight: stop it and revoke its token, so it can neither finish nor publish
	// into the item (ADR-0133 §1). The engine ignores it either way; this frees the sandbox.
	if factoryv1alpha1.IsSuperseded(run.Labels) {
		if err := handle.Cancel(ctx); err != nil {
			logf.FromContext(ctx).Error(err, "Could not cancel a superseded run", "agentrun", run.Name)
		}
		r.revoke(run.Name)
		return r.setPhase(ctx, &run, factoryv1alpha1.RunFailed, "Superseded", "a restart superseded this run")
	}

	if run.Status.Phase == "" {
		// Record the commit the run's checkout started at (rule 14): the resolved primary seed. It is written once, when
		// the run starts, because the run is never re-based once its directory exists (rule 6, ADR-0127).
		run.Status.BaseCommit = primaryCommit(runJob.Seeds)
		// The notes delivered to this run are recorded once, when it starts; a succeeded run then addresses them.
		run.Status.Feedback = delivery.Feedback
		run.Status.InputArtifacts = delivery.InputArtifacts
		run.Status.Definitions = delivery.Definitions()
		// The isolation the run's sandbox got, as the backend reports it (ADR-0198 §4).
		if ir, ok := handle.(runtimepkg.IsolationReporter); ok {
			if class, rc := ir.Isolation(); class != "" {
				run.Status.Isolation = &factoryv1alpha1.IsolationStatus{Class: class, RuntimeClass: rc}
				if ce, ok := handle.(runtimepkg.CanaryExemptReporter); ok {
					run.Status.Isolation.CanaryExempt = ce.CanaryExempt()
				}
			}
		}
		// The image the agent runs in, as the backend reports it (ADR-0205).
		if ir, ok := handle.(runtimepkg.ImageReporter); ok {
			run.Status.Image = ir.Image()
		}
		return r.setPhase(ctx, &run, factoryv1alpha1.RunRunning, "RunStarted", "run started")
	}

	result, done, err := handle.Poll(ctx)
	if err != nil {
		// A poll error is the backend failing to observe the run (an API error), not the run failing: back off and
		// record it; the backend itself turns a run that can never report into a failure (ADR-0178, never stall).
		if r.Events != nil {
			r.Events.Eventf(&run, corev1.EventTypeWarning, "PollFailed", "could not observe the run: %v", err)
		}
		return ctrl.Result{}, err
	}

	r.recordReported(ctx, run.Name, handle)

	if !done {
		return ctrl.Result{RequeueAfter: 2 * time.Second}, nil
	}

	switch result.Status {
	case runtimepkg.RunSucceeded:
		// A fan-out branch is read-only on the code: its export is never ingested (ADR-0170 §2).
		var commit string
		if run.Spec.FanOut == nil {
			commit, err = r.ingestExport(ctx, run.Name, handle)
			if err != nil {
				return r.fail(ctx, &run, "IngestFailed", err)
			}
		}
		run.Status.ExportRef = commit
		run.Status.Change = r.changeSummary(ctx, run.Status.BaseCommit, commit)
		run.Status.Result = &factoryv1alpha1.AgentRunResult{
			Outcome:   result.Outcome,
			Summary:   result.Message,
			Questions: result.Questions,
		}
		// The run's reported artifacts become durable, addressable resources (ADR-0113 §2). A schema violation fails
		// the run (nothing is recorded); a transient error requeues, since artifact creation is idempotent.
		if err := r.recordArtifacts(ctx, &run, result.Artifacts); err != nil {
			var rejected *artifactRejectedError
			if errors.As(err, &rejected) {
				return r.failClass(ctx, &run, "ArtifactRejected", factoryv1alpha1.FailureClassAgent, err)
			}
			return ctrl.Result{}, err
		}
		// Whether every declared output is recorded is the factory's fact about the run (ADR-0176 §3): a run that ends
		// without one is an incomplete attempt the engine retries or blocks on — never a success it waits on forever.
		reader := r.Outputs
		if reader == nil {
			reader = r.Client
		}
		missing, err := artifact.Missing(ctx, reader, &run)
		if err != nil {
			return ctrl.Result{}, err
		}
		if len(run.Spec.Outputs) > 0 {
			cond := metav1.Condition{Type: OutputsRecordedCondition, Status: metav1.ConditionTrue, Reason: "Recorded",
				Message: "every declared output is recorded", ObservedGeneration: run.Generation}
			if len(missing) > 0 {
				cond.Status, cond.Reason = metav1.ConditionFalse, MissingOutputReason
				cond.Message = fmt.Sprintf("the run ended without recording its declared output(s): %s", strings.Join(missing, ", "))
				// An incomplete run is an agent failure (ADR-0176 §3, ADR-0178 §1): the stage classifies it.
				run.Status.FailureClass = factoryv1alpha1.FailureClassAgent
			}
			meta.SetStatusCondition(&run.Status.Conditions, cond)
		}
		r.revoke(run.Name)
		return r.setPhase(ctx, &run, factoryv1alpha1.RunSucceeded, "RunSucceeded", "run succeeded")
	default:
		msg := result.Message
		if msg == "" {
			msg = "run failed"
		}
		reason, class := "RunFailed", factoryv1alpha1.FailureClassAgent
		if result.FailureClass == runtimepkg.FailureInfrastructure {
			// The sandbox failed, not the agent's work (ADR-0178): the reason and class say so.
			reason, class = "InfrastructureFailure", factoryv1alpha1.FailureClassInfrastructure
		}
		return r.failClass(ctx, &run, reason, class, errors.New(msg))
	}
}

// OutputsRecordedCondition reports whether a finished run recorded every declared output (ADR-0176 §3); its
// MissingOutputReason message names the missing types.
const (
	OutputsRecordedCondition = "OutputsRecorded"
	MissingOutputReason      = "MissingOutput"
)

// runSessionFinalizer keeps an AgentRun until the backend has reclaimed its session directory (ADR-0133 §8).
const runSessionFinalizer = "factory.ai-dlc.io/run-session-cleanup"

// SetupWithManager sets up the controller with the Manager.
func (r *AgentRunReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&factoryv1alpha1.AgentRun{}).
		Named("agentrun").
		Complete(r)
}

// maxArtifactContentBytes bounds an artifact's body (256 KiB), mirroring the CRD's MaxLength marker on
// ArtifactSpec.Content. A run that reports a larger artifact is rejected, not requeued (ADR-0113 §3).
const maxArtifactContentBytes = 262144

// recordArtifacts turns the run's reported (untrusted) artifact drafts into durable Artifact resources owned by the
// item (ADR-0113 §2/§3). A draft whose type is not one of the run's declared outputs is refused — a note is recorded
// on the run and nothing is created — mirroring the `publish_artifact` tool, so a stray artifact a model reports never
// fails the run (AC-M19-4). A declared output that is non-conforming (an oversize body or a schema violation) still
// fails the run, recording nothing: a model cannot advance on malformed output (ADR-0113 §3). Names are deterministic
// (`<run>-<type>`), so re-reconciling creates no duplicate.
func (r *AgentRunReconciler) recordArtifacts(ctx context.Context, run *factoryv1alpha1.AgentRun, drafts []runtimepkg.Artifact) error {
	if len(drafts) == 0 {
		return nil
	}
	// A missing resolver is control-plane misconfiguration: a transient error requeues the reconcile. It is never a
	// rejection, which would fail the run (ADR-0113 §3).
	if r.ArtifactTypes == nil {
		return fmt.Errorf("no artifact type resolver is configured")
	}
	var item factoryv1alpha1.WorkItem
	if err := r.Get(ctx, client.ObjectKey{Namespace: run.Namespace, Name: run.Spec.WorkItemRef.Name}, &item); err != nil {
		return client.IgnoreNotFound(err)
	}

	// Validate every draft before recording any, so a rejection records nothing (ADR-0113 §3). A draft whose type the
	// run did not declare is refused, not rejected: the two paths (the tool and the result fallback) agree (AC-M19-4).
	resolved := make([]resolvedArtifact, 0, len(drafts))
	var refused []string
	for _, draft := range drafts {
		if draft.Type == "" {
			continue
		}
		// An undeclared type is refused: the run declared its outputs, so a stray artifact a model reports is recorded
		// as a note and nothing is created — the run continues (the same contract as `publish_artifact`, ADR-0113 §3).
		if !artifact.DeclaredOutput(run.Spec.Outputs, draft.Type) {
			refused = append(refused, draft.Type)
			continue
		}
		// An oversize body is a rejection: it could never be stored, so requeueing would loop forever.
		if len(draft.Content) > maxArtifactContentBytes {
			return &artifactRejectedError{fmt.Errorf("artifact %q is %d bytes, over the %d-byte limit",
				draft.Type, len(draft.Content), maxArtifactContentBytes)}
		}
		// A declared output whose ArtifactType cannot be resolved is a rejection (the factory is misconfigured).
		typ, err := r.ArtifactTypes.Resolve(ctx, draft.Type)
		if err != nil {
			return &artifactRejectedError{err}
		}
		// The type is the single source of truth for the format: validate the content when it is json.
		if typ.Schema != nil && factoryv1alpha1.ArtifactFormat(typ.Format) == factoryv1alpha1.ArtifactJSON {
			if err := typ.Schema.ValidateJSON(draft.Content); err != nil {
				return &artifactRejectedError{fmt.Errorf("artifact %q: %w", draft.Type, err)}
			}
		}
		resolved = append(resolved, resolvedArtifact{draft: draft})
	}

	if len(refused) > 0 {
		// The refusal is a note on the run, persisted by the caller's status update; the run still succeeds.
		meta.SetStatusCondition(&run.Status.Conditions, metav1.Condition{
			Type:               "Artifacts",
			Status:             metav1.ConditionFalse,
			Reason:             "UndeclaredArtifact",
			Message:            "refused reported artifact type(s) the run did not declare as outputs: " + strings.Join(refused, ", "),
			ObservedGeneration: run.Generation,
		})
	}

	for _, ra := range resolved {
		if err := r.recordArtifact(ctx, run, &item, ra); err != nil {
			return err
		}
	}
	return nil
}

// recordArtifact records one artifact through the shared recorder (owned by the item, produced by the run, superseding
// an older one of the same (stage, type); ADR-0113 §1/§3).
func (r *AgentRunReconciler) recordArtifact(ctx context.Context, run *factoryv1alpha1.AgentRun, item *factoryv1alpha1.WorkItem, ra resolvedArtifact) error {
	_, err := artifact.Record(ctx, r.Client, item, run, ra.draft.Type, ra.draft.Content)
	return err
}

// resolvedArtifact is a validated draft ready to be recorded.
type resolvedArtifact struct {
	draft runtimepkg.Artifact
}

// artifactRejectedError marks a reported artifact the controller rejected (a declared output whose type cannot be
// resolved, an oversize body or a schema violation); the run fails with it, so a model cannot advance on malformed
// output (ADR-0113 §3). A draft whose type the run did not declare is refused, not rejected (AC-M19-4).
type artifactRejectedError struct{ err error }

func (e *artifactRejectedError) Error() string { return e.err.Error() }
func (e *artifactRejectedError) Unwrap() error { return e.err }

// sandboxProfile resolves the SandboxProfile named by the item's repository `sandboxRef` (ADR-0116 §3). The item's
// repositories are the run's seeds (AC-M3-3); the first seed whose repository names a profile wins, so the resolution
// is deterministic. A seed repository that cannot be resolved, or a declared `sandboxRef` whose profile cannot be
// resolved, is an error: the run fails rather than silently weakening the sandbox by starting with the data plane's
// default. A repository that names no profile yields the zero profile (the data plane then applies its default).
func (r *AgentRunReconciler) sandboxProfile(ctx context.Context, run *factoryv1alpha1.AgentRun) (runtimepkg.SandboxProfile, error) {
	if r.Repositories == nil || r.SandboxProfiles == nil {
		return runtimepkg.SandboxProfile{}, nil
	}
	for _, seed := range run.Spec.Seeds {
		if seed.Repository == "" {
			continue
		}
		repo, err := r.Repositories.Resolve(ctx, seed.Repository)
		if err != nil {
			return runtimepkg.SandboxProfile{}, fmt.Errorf("resolve repository %q of run %s: %w", seed.Repository, run.Name, err)
		}
		if repo.SandboxRef == "" {
			continue
		}
		sp, err := r.SandboxProfiles.Resolve(ctx, repo.SandboxRef)
		if err != nil {
			return runtimepkg.SandboxProfile{}, fmt.Errorf("resolve sandbox profile %q declared by repository %q of run %s: %w",
				repo.SandboxRef, seed.Repository, run.Name, err)
		}
		return toRuntimeProfile(sp), nil
	}
	return runtimepkg.SandboxProfile{}, nil
}

// toRuntimeProfile projects a resolved SandboxProfile to the boundary value carried in the run job. Every field the
// resolved definition carries is projected, so the boundary value is not lossy.
func toRuntimeProfile(sp sandboxprofile.SandboxProfile) runtimepkg.SandboxProfile {
	out := runtimepkg.SandboxProfile{
		Name:                  sp.Name,
		Image:                 sp.Image,
		Resources:             runtimepkg.SandboxResources{CPU: sp.Resources.CPU, Memory: sp.Resources.Memory, Pids: sp.Resources.Pids, Timeout: sp.Resources.Timeout},
		Env:                   sp.Env,
		User:                  sp.User,
		AcceptWeakerIsolation: sp.AcceptWeakerIsolation,
		Isolation:             runtimeIsolation(sp.Isolation),
		Network:               runtimepkg.SandboxNetwork{Mode: sp.Network.Mode, Allow: sp.Network.Allow},
		Filesystem: runtimepkg.SandboxFilesystem{
			Workspace:    sp.Filesystem.Workspace,
			RootReadOnly: sp.Filesystem.RootReadOnly,
			Tmpfs:        sp.Filesystem.Tmpfs,
		},
	}
	for _, t := range sp.Tools {
		out.Tools = append(out.Tools, runtimepkg.SandboxTool{Name: t.Name, Provides: t.Provides, ViaType: t.ViaType, With: t.With})
	}
	for _, c := range sp.Caches {
		out.Caches = append(out.Caches, runtimepkg.SandboxCache{Name: c.Name, Env: c.Env, RunAccess: c.RunAccess})
	}
	return out
}

func (r *AgentRunReconciler) recordReported(ctx context.Context, name string, handle runtimepkg.Run) {
	if r.Recorder == nil {
		return
	}
	events, err := handle.Events(ctx, 0)
	if err != nil {
		return
	}
	for _, e := range events {
		_ = r.Recorder.Report(ctx, name, e.Seq, e.Role, e.Content)
	}
}

func (r *AgentRunReconciler) ingestExport(ctx context.Context, name string, handle runtimepkg.Run) (string, error) {
	exp, err := handle.Export(ctx)
	if err != nil {
		return "", err
	}
	if exp.Path == "" {
		return "", nil
	}
	return r.Ingestor.Ingest(ctx, name, exp)
}

func seeds(in []factoryv1alpha1.Seed) []runtimepkg.Seed {
	out := make([]runtimepkg.Seed, 0, len(in))
	for _, s := range in {
		out = append(out, runtimepkg.Seed{Repository: s.Repository, Commit: s.Commit, Path: s.Path})
	}
	return out
}

// repositoryNames returns the item's Repository CR names from the run's seeds, in order, deduplicated. The seeds name
// the item's repositories (the workspaces are created from `item.spec.repositoryRefs`), so the run job carries exactly
// the names the agent may use as `<repository>` in a readiness-check identity (ADR-0114 §3).
func repositoryNames(seeds []factoryv1alpha1.Seed) []string {
	seen := make(map[string]bool, len(seeds))
	var out []string
	for _, s := range seeds {
		if s.Repository == "" || seen[s.Repository] {
			continue
		}
		seen[s.Repository] = true
		out = append(out, s.Repository)
	}
	return out
}

// runSpec builds the run job. It delivers the resolved agent, its skills and the stage's inputs (ADR-0118 §8), and
// resolves each declared output's ArtifactType to its format and JSON Schema, so the agent is told the required shape
// (ADR-0113 §5). A type that cannot be resolved is logged and delivered by name only; the reported artifact is still
// validated (and rejected if the type is unknown).
func (r *AgentRunReconciler) runSpec(ctx context.Context, run *factoryv1alpha1.AgentRun, d runDelivery) (runtimepkg.RunSpec, error) {
	seeds, err := r.resolveSeeds(ctx, run)
	if err != nil {
		return runtimepkg.RunSpec{}, err
	}
	spec := runtimepkg.RunSpec{
		Protocol:  runtimepkg.Protocol,
		Namespace: run.Namespace,
		Run:       run.Name,
		RunUID:    string(run.UID),
		// The run's user prompt is just the task: the data plane owns the input index (it writes the files and knows
		// their content-derived extension), so the control plane never builds one (ADR-0118 §4/§8).
		Task:       runtimepkg.Task{User: run.Spec.Task},
		MaxSteps:   d.MaxSteps,
		TTLSeconds: run.Spec.TTLSeconds,
		// The model is the resolved tier as `tier:<tier>` (the model proxy's convention, ADR-0116 §2), never a bare
		// tier.
		Model: runtimepkg.ModelEndpoint{Name: d.Model},
		Agent: d.Agent,
		// The subagents the run's agent may launch (ADR-0118 §6).
		Subagents: d.Subagents,
		Skills:    d.Skills,
		Inputs:    d.Inputs,
		// The item's repositories (the run's seeds) travel with the run, so the agent can name the right repository in a
		// readiness-check identity instead of inventing one from the checkout (ADR-0114 §3).
		Repositories: repositoryNames(run.Spec.Seeds),
		Unit:         run.Spec.Unit,
		ReadOnly:     run.Spec.FanOut != nil,
		// The step's declared outcomes travel with the run so the data plane requires one of them in `finish`
		// (ADR-0117 §3): a step that declares outcomes never completes with an invented verdict.
		Outcomes: run.Spec.Outcomes,
		Seeds:    seeds,
	}
	for _, name := range run.Spec.Outputs {
		output := runtimepkg.Output{Type: name}
		if r.ArtifactTypes != nil {
			if typ, err := r.ArtifactTypes.Resolve(ctx, name); err == nil {
				output.Format = typ.Format
				if typ.Schema != nil {
					output.Schema = typ.Schema.Raw()
				}
				output.Requirements = contentcheck.Requirements(typ.Markdown)
			} else {
				logf.FromContext(ctx).Error(err, "could not resolve an output artifact type; delivering the name only",
					"run", run.Name, "type", name)
			}
		}
		spec.Outputs = append(spec.Outputs, output)
	}
	return spec, nil
}

// resolveSeeds builds the run job's seeds. A run with no candidate starts from its seed's pinned base (the workspace,
// ADR-0122 §1). A run with a candidate starts its checkout from that commit instead — the item's current code state —
// so a later run sees the code an earlier run produced; the candidate's objects live in the factory mirror its export
// was ingested into, so the primary seed's path becomes that mirror (ADR-0127). The candidate is resolved **here**, at
// run start, from the item's current `status.candidateCommit` — never frozen when the run was created: the engine
// creates a run once (a deterministic name), and the export that becomes the candidate lands afterwards, so a
// creation-time snapshot would leave the run on the pinned base forever (the live bug). A run that names a candidate
// whose mirror cannot be located fails rather than silently reviewing the pinned base.
func (r *AgentRunReconciler) resolveSeeds(ctx context.Context, run *factoryv1alpha1.AgentRun) ([]runtimepkg.Seed, error) {
	seeds := make([]runtimepkg.Seed, 0, len(run.Spec.Seeds))
	for _, s := range run.Spec.Seeds {
		seeds = append(seeds, runtimepkg.Seed{Repository: s.Repository, Commit: s.Commit, Path: s.Path})
	}
	candidate, err := r.itemCandidate(ctx, run)
	if err != nil {
		return nil, err
	}
	if candidate == "" {
		return seeds, nil
	}
	if r.Mirror == nil {
		return nil, fmt.Errorf("run %s starts from candidate %s but no factory mirror is configured", run.Name, candidate)
	}
	mirror, err := r.Mirror.Locate(ctx, candidate)
	if err != nil {
		return nil, fmt.Errorf("locate the mirror holding the candidate commit %s for run %s: %w", candidate, run.Name, err)
	}
	// Override the primary seed (the first with a materialized path, as the backend's primarySeed selects), so the
	// checkout is of the repository at the candidate commit.
	for i := range seeds {
		if seeds[i].Path != "" {
			seeds[i].Commit = candidate
			seeds[i].Path = mirror
			return seeds, nil
		}
	}
	return nil, fmt.Errorf("run %s starts from candidate %s but has no seed to check out", run.Name, candidate)
}

// itemCandidate is the item's current candidate commit — the code state the item has most recently produced — read at
// run start. Reading it from the item (rule 6: a property of the resource, never in-memory state) is what makes the
// resolution level-triggered: a run created before an earlier run exported still starts from the current candidate, and
// a restart re-derives the same base. A run whose item is gone (a hand-made run in a test) has no candidate.
func (r *AgentRunReconciler) itemCandidate(ctx context.Context, run *factoryv1alpha1.AgentRun) (string, error) {
	if run.Spec.WorkItemRef.Name == "" {
		return "", nil
	}
	var item factoryv1alpha1.WorkItem
	if err := r.Get(ctx, client.ObjectKey{Namespace: run.Namespace, Name: run.Spec.WorkItemRef.Name}, &item); err != nil {
		return "", client.IgnoreNotFound(err)
	}
	return item.Status.CandidateCommit, nil
}

// primaryCommit is the commit the run's working tree starts at: the first seed with a materialized path, mirroring the
// backend's primarySeed. It is recorded on the run's status at start, so what the run's export is diffed against is
// observable (ADR-0122 §2).
func primaryCommit(seeds []runtimepkg.Seed) string {
	for _, s := range seeds {
		if s.Path != "" {
			return s.Commit
		}
	}
	return ""
}

// runDelivery is the agent, its skills and the stage's inputs a run job carries to the data plane (ADR-0118 §8).
type runDelivery struct {
	// Agent is the OpenCode agent the run selects; zero when the run names no agent (a hand-made run in a test).
	Agent runtimepkg.Agent
	// Subagents are the agents the run's agent may launch (ADR-0118 §6); empty when it may launch none.
	Subagents []runtimepkg.Agent
	// Model is the requested model as `tier:<tier>`, resolved by the proxy (rule 17); empty when no tier is declared.
	Model string
	// Skills are the factory skills delivered to the run.
	Skills []runtimepkg.Skill
	// Inputs are the stage's input artifacts, delivered as files (ADR-0118 §4).
	Inputs []runtimepkg.Input
	// Feedback names the submitted notes delivered to the run (ADR-0140 §3).
	Feedback []string
	// InputArtifacts name the artifacts delivered as the stage's declared inputs (ADR-0175).
	InputArtifacts []string
	// MissingInputs are the input types the stage declared that the item has not produced (ADR-0121 §3). The run
	// proceeds without them; the fact is recorded on the run, never silently assumed.
	MissingInputs []string
	// MaxSteps is the run's resolved model-step budget: the step's own budget, else the agent's, else the factory
	// default (ADR-0118 §2). The data plane enforces it and the run ends at it.
	MaxSteps int32
}

// Definitions are the delivered definitions' versions (ADR-0196 §4): a content hash per Agent and Skill.
func (d runDelivery) Definitions() []factoryv1alpha1.DefinitionVersion {
	var out []factoryv1alpha1.DefinitionVersion
	if d.Agent.ID != "" {
		out = append(out, factoryv1alpha1.DefinitionVersion{Kind: "Agent", Name: d.Agent.ID, Hash: contentHash(d.Agent)})
	}
	for _, a := range d.Subagents {
		out = append(out, factoryv1alpha1.DefinitionVersion{Kind: "Agent", Name: a.ID, Hash: contentHash(a)})
	}
	for _, s := range d.Skills {
		out = append(out, factoryv1alpha1.DefinitionVersion{Kind: "Skill", Name: s.ID, Hash: contentHash(s)})
	}
	return out
}

// contentHash is the first 12 hex digits of the SHA-256 of v's JSON encoding.
func contentHash(v any) string {
	b, _ := json.Marshal(v)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])[:12]
}

// delivery resolves what the run job carries: the stage's agent (its body, tools and tier), the agent's skills and the
// stage's inputs (ADR-0118 §8). A named agent the control plane cannot resolve, or a skill it cannot resolve, is an
// error: the run fails rather than starting without its system prompt.
func (r *AgentRunReconciler) delivery(ctx context.Context, run *factoryv1alpha1.AgentRun) (runDelivery, error) {
	var out runDelivery
	if r.Agents != nil && run.Spec.AgentRef.Name != "" {
		a, err := r.Agents.Resolve(ctx, run.Spec.AgentRef.Name)
		if err != nil {
			return runDelivery{}, fmt.Errorf("resolve agent %q of run %s: %w", run.Spec.AgentRef.Name, run.Name, err)
		}
		// The budget is the step's, else the agent's, else the factory default (ADR-0118 §2).
		budget := runBudget(run.Spec.MaxSteps, a.MaxSteps)
		out.MaxSteps = budget
		out.Agent = runtimepkg.Agent{
			ID:     a.Name,
			System: a.Prompt,
			Mode:   modeOrPrimary(a.Mode),
			Steps:  int(budget),
			Tools:  a.Tools,
		}
		out.Model = tierName(run.Spec.ModelTier, a.ModelTier)
		// The step's skills come from the run's explicit skillRefs (a step's own skillRefs, ADR-0117 §3), or the
		// agent's own skillRefs when the run names none (a single-agent stage).
		names := localRefNames(run.Spec.SkillRefs)
		if len(names) == 0 {
			names = a.SkillRefs
		}
		skills, err := r.resolveSkills(ctx, names)
		if err != nil {
			return runDelivery{}, err
		}
		out.Skills = skills
		// The run's agent may launch the factory's subagents (ADR-0118 §6): deliver each `subagent`/`all` agent and
		// the union of the primary's and the subagents' skills, so the child has the skills it declares.
		subagents, subSkillNames, err := r.resolveSubagents(ctx, run, a.Name, budget)
		if err != nil {
			return runDelivery{}, err
		}
		out.Subagents = subagents
		subSkills, err := r.resolveSkills(ctx, subSkillNames)
		if err != nil {
			return runDelivery{}, err
		}
		out.Skills = mergeSkills(out.Skills, subSkills)
	} else if run.Spec.ModelTier != "" {
		out.Model = tierName("", run.Spec.ModelTier)
	}
	// A run with no resolved agent still gets a budget: the step's own, else the factory default (ADR-0118 §2).
	if out.MaxSteps == 0 {
		out.MaxSteps = runBudget(run.Spec.MaxSteps, 0)
	}
	inputs, inputNames, missing, err := r.resolveInputs(ctx, run)
	if err != nil {
		return runDelivery{}, err
	}
	out.InputArtifacts = inputNames
	// The item's submitted feedback for this stage/step is delivered as an input file the agent reads (ADR-0123 §2),
	// so a human's revision reaches the next run of that stage/step without a shared prompt (ADR-0121).
	feedback, feedbackNames, err := r.resolveFeedback(ctx, run)
	if err != nil {
		return runDelivery{}, err
	}
	out.Feedback = feedbackNames
	// A gate a human rejected with a reason sends the item back; the reason reaches the runs that redo the work
	// (ADR-0135 §3), as the workflow promises ("the reason reaches the reviewer").
	rejection, err := r.resolveRejections(ctx, run)
	if err != nil {
		return runDelivery{}, err
	}
	// A human's answers to the stage's decision sheet are delivered to the stage's next runs (ADR-0139 §1).
	decisions, err := r.resolveDecisionAnswers(ctx, run)
	if err != nil {
		return runDelivery{}, err
	}
	// A planning run is told which readiness checks exist, so its obligations name declared checks (ADR-0147).
	checks, err := r.resolveReadinessChecks(ctx, run)
	if err != nil {
		return runDelivery{}, err
	}
	// The code review is told the item's manual obligations to assess (ADR-0153).
	obligationsInput, err := r.resolveReviewObligations(ctx, run)
	if err != nil {
		return runDelivery{}, err
	}
	out.Inputs = append(append(append(append(append(inputs, feedback...), rejection...), decisions...), checks...), obligationsInput...)
	out.MissingInputs = missing
	return out, nil
}

// resolveSkills resolves each skill name to the value the run job carries. A skill the control plane cannot resolve
// fails the run: the agent declared it, so it must exist.
func (r *AgentRunReconciler) resolveSkills(ctx context.Context, names []string) ([]runtimepkg.Skill, error) {
	if len(names) == 0 || r.Skills == nil {
		return nil, nil
	}
	out := make([]runtimepkg.Skill, 0, len(names))
	for _, name := range names {
		s, err := r.Skills.Resolve(ctx, name)
		if err != nil {
			return nil, fmt.Errorf("resolve skill %q: %w", name, err)
		}
		out = append(out, runtimepkg.Skill{ID: s.Name, Description: s.Description, Instructions: s.Instructions})
	}
	return out, nil
}

// resolveInputs resolves the stage's declared input artifact types to the item's newest live artifact of each type (the
// signal included: its live version, ADR-0175), so the run job delivers them as files with a short index (ADR-0118 §4).
// It returns the delivered inputs, their artifact names and the types the item has not produced: a declared input with
// no artifact yet is skipped from delivery but reported as missing, so the run proceeds visibly (ADR-0121 §3).
func (r *AgentRunReconciler) resolveInputs(ctx context.Context, run *factoryv1alpha1.AgentRun) ([]runtimepkg.Input, []string, []string, error) {
	if len(run.Spec.Inputs) == 0 && len(run.Spec.InputsFrom) == 0 {
		return nil, nil, nil, nil
	}
	var artifacts factoryv1alpha1.ArtifactList
	if err := r.List(ctx, &artifacts, client.InNamespace(run.Namespace)); err != nil {
		return nil, nil, nil, err
	}
	out := make([]runtimepkg.Input, 0, len(run.Spec.Inputs))
	var names, missing []string
	for _, typ := range run.Spec.Inputs {
		a := newestArtifact(artifacts.Items, run.Spec.WorkItemRef.Name, typ)
		// A control-plane-produced input is recorded on demand and delivered only as produced now (ADR-0157).
		if produce, ok := inputProducers[typ]; ok {
			produced, err := produce(r, ctx, run)
			if err != nil {
				return nil, nil, nil, err
			}
			a = produced
		}
		if a == nil {
			missing = append(missing, typ)
			continue
		}
		in := runtimepkg.Input{Type: typ, Content: a.Spec.Content}
		if r.ArtifactTypes != nil {
			if at, err := r.ArtifactTypes.Resolve(ctx, typ); err == nil {
				in.Description = at.Description
			}
		}
		out = append(out, in)
		names = append(names, a.Name)
	}
	// Every branch output of an earlier fan-out step's newest round, one file per branch (ADR-0170 §1).
	for _, from := range run.Spec.InputsFrom {
		outs, err := fanout.Collect(ctx, r.Client, run.Namespace, run.Spec.WorkItemRef.Name, run.Spec.Stage, from.From, from.Type)
		if err != nil {
			return nil, nil, nil, err
		}
		delivered := 0
		for _, o := range outs {
			if o.Artifact == nil {
				continue
			}
			out = append(out, runtimepkg.Input{Type: from.Type, Name: from.Type + "-" + strings.ReplaceAll(o.ID, "@", "-"), Content: o.Artifact.Spec.Content,
				Description: branchInputDescription(o, from.From)})
			names = append(names, o.Artifact.Name)
			delivered++
		}
		if delivered == 0 {
			missing = append(missing, from.Type)
		}
	}
	return out, names, missing, nil
}

// resolveFeedback delivers the item's submitted, not yet addressed feedback for this run's stage/step as one input file
// (ADR-0123 §2, ADR-0140 §3): each note's quote and comment, oldest first, with the version of the artifact the human
// read. A note is addressed once a succeeded, non-superseded run other than this one lists it in status.feedback, so
// every note reaches one effective run; a failed or superseded run does not consume it. It returns the delivered names.
func (r *AgentRunReconciler) resolveFeedback(ctx context.Context, run *factoryv1alpha1.AgentRun) ([]runtimepkg.Input, []string, error) {
	var list factoryv1alpha1.FeedbackList
	if err := r.List(ctx, &list, client.InNamespace(run.Namespace)); err != nil {
		return nil, nil, err
	}
	addressed, err := r.addressedFeedback(ctx, run)
	if err != nil {
		return nil, nil, err
	}
	var notes []factoryv1alpha1.Feedback
	for i := range list.Items {
		fb := &list.Items[i]
		if fb.Spec.WorkItemRef.Name != run.Spec.WorkItemRef.Name || !fb.Spec.Submitted || addressed[fb.Name] {
			continue
		}
		if fb.Spec.ProducedBy.Stage != run.Spec.Stage || fb.Spec.ProducedBy.Step != run.Spec.Step {
			continue
		}
		notes = append(notes, *fb)
	}
	if len(notes) == 0 {
		return nil, nil, nil
	}
	sort.SliceStable(notes, func(i, j int) bool {
		a, b := notes[i], notes[j]
		if !a.CreationTimestamp.Equal(&b.CreationTimestamp) {
			return a.CreationTimestamp.Before(&b.CreationTimestamp)
		}
		return a.Name < b.Name
	})
	versions := map[string]string{}
	for _, n := range notes {
		name := n.Spec.TargetRef.Name
		if _, done := versions[name]; done || name == "" {
			continue
		}
		var a factoryv1alpha1.Artifact
		if err := r.Get(ctx, client.ObjectKey{Namespace: run.Namespace, Name: name}, &a); err == nil {
			versions[name] = a.Spec.Content
		}
	}
	names := make([]string, 0, len(notes))
	for _, n := range notes {
		names = append(names, n.Name)
	}
	return []runtimepkg.Input{{
		Type:        "feedback",
		Description: "Inline feedback from a human on your previous output for this stage; revise it accordingly.",
		Content:     renderFeedback(notes, versions),
	}}, names, nil
}

// addressedFeedback is the set of notes a succeeded, non-superseded run of the item (other than run) received.
func (r *AgentRunReconciler) addressedFeedback(ctx context.Context, run *factoryv1alpha1.AgentRun) (map[string]bool, error) {
	var runs factoryv1alpha1.AgentRunList
	if err := r.List(ctx, &runs, client.InNamespace(run.Namespace)); err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, other := range runs.Items {
		if other.Name == run.Name || other.Spec.WorkItemRef.Name != run.Spec.WorkItemRef.Name ||
			other.Status.Phase != factoryv1alpha1.RunSucceeded || factoryv1alpha1.IsSuperseded(other.Labels) {
			continue
		}
		for _, n := range other.Status.Feedback {
			out[n] = true
		}
	}
	return out, nil
}

// resolveDecisionAnswers delivers the item's decision ledger (ADR-0149 §2) as one `decision-ledger` input to the runs
// of a stage whose decisions a human answered, so a regenerated plan records them under `resolved` and never re-asks
// them. Answering is data for the planner, never an approval.
func (r *AgentRunReconciler) resolveDecisionAnswers(ctx context.Context, run *factoryv1alpha1.AgentRun) ([]runtimepkg.Input, error) {
	var list factoryv1alpha1.ClarificationList
	if err := r.List(ctx, &list, client.InNamespace(run.Namespace)); err != nil {
		return nil, err
	}
	stageAnswered := false
	for _, c := range list.Items {
		if c.Spec.WorkItemRef.Name == run.Spec.WorkItemRef.Name && c.Spec.Stage == run.Spec.Stage && len(c.Spec.DecisionAnswers) > 0 &&
			!factoryv1alpha1.IsSuperseded(c.Labels) {
			stageAnswered = true
		}
	}
	if !stageAnswered {
		return nil, nil
	}
	ledger := decisions.Build(run.Spec.WorkItemRef.Name, list.Items)
	return []runtimepkg.Input{{
		Type:        "decision-ledger",
		Description: "The decisions a human decided on this stage's decision sheet; record them under `resolved`, never ask them again.",
		Content:     ledger.Render(),
	}}, nil
}

// resolveRejections delivers, as one `gate-decision` input, the reason of every gate of the item whose latest live
// decision is a reject (ADR-0135 §3). A gate approved later stops being delivered, so a reason reaches exactly the
// runs that redo the rejected work; a superseded approval is history and is never delivered.
func (r *AgentRunReconciler) resolveRejections(ctx context.Context, run *factoryv1alpha1.AgentRun) ([]runtimepkg.Input, error) {
	var list factoryv1alpha1.ApprovalList
	if err := r.List(ctx, &list, client.InNamespace(run.Namespace)); err != nil {
		return nil, err
	}
	latest := map[string]*factoryv1alpha1.Approval{}
	for i := range list.Items {
		a := &list.Items[i]
		if a.Spec.WorkItemRef.Name != run.Spec.WorkItemRef.Name || a.Spec.Decision == "" || factoryv1alpha1.IsSuperseded(a.Labels) {
			continue
		}
		if a.Spec.Stage == run.Spec.Stage {
			continue
		}
		cur := latest[a.Spec.Stage]
		if cur == nil || a.CreationTimestamp.After(cur.CreationTimestamp.Time) ||
			(a.CreationTimestamp.Equal(&cur.CreationTimestamp) && a.Name > cur.Name) {
			latest[a.Spec.Stage] = a
		}
	}
	var rejected []*factoryv1alpha1.Approval
	for _, a := range latest {
		if a.Spec.Decision == "reject" && strings.TrimSpace(a.Spec.Comment) != "" {
			rejected = append(rejected, a)
		}
	}
	if len(rejected) == 0 {
		return nil, nil
	}
	sort.Slice(rejected, func(i, j int) bool { return rejected[i].Name < rejected[j].Name })
	var b strings.Builder
	b.WriteString("# A human rejected the previous result\n\n")
	b.WriteString("The work was sent back at a human gate. Address the reason below in this attempt.\n\n")
	for _, a := range rejected {
		fmt.Fprintf(&b, "## Gate `%s`\n\n", a.Spec.Stage)
		if a.Spec.DecidedBy != "" {
			fmt.Fprintf(&b, "_rejected by %s_\n\n", a.Spec.DecidedBy)
		}
		fmt.Fprintf(&b, "%s\n\n", strings.TrimSpace(a.Spec.Comment))
	}
	return []runtimepkg.Input{{
		Type:        "gate-decision",
		Description: "Why a human rejected the previous result at a gate; address it in this attempt.",
		Content:     b.String(),
	}}, nil
}

// renderFeedback renders the submitted notes as the Markdown file the agent reads (ADR-0123 §2, ADR-0140 §3): each
// note's selected passage and the human's comment, oldest first (a later note wins where notes conflict), and the
// version of the artifact the human read, so the agent revises exactly that and keeps the rest.
func renderFeedback(notes []factoryv1alpha1.Feedback, versions map[string]string) string {
	var b strings.Builder
	b.WriteString("# Inline feedback\n\n")
	b.WriteString("A human reviewed your previous output for this stage and asked for the changes below. ")
	b.WriteString("Revise the version they read: apply every note (later notes win where they conflict) and keep the rest.\n\n")
	for i, n := range notes {
		fmt.Fprintf(&b, "## Note %d\n\n", i+1)
		if n.Spec.Author != "" {
			fmt.Fprintf(&b, "_from %s_ — on `%s`\n\n", n.Spec.Author, n.Spec.TargetRef.Name)
		}
		if q := strings.TrimSpace(n.Spec.Quote); q != "" {
			fmt.Fprintf(&b, "> %s\n\n", strings.ReplaceAll(q, "\n", "\n> "))
		}
		fmt.Fprintf(&b, "%s\n\n", n.Spec.Comment)
	}
	names := make([]string, 0, len(versions))
	for name := range versions {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		fmt.Fprintf(&b, "## The version the human read: `%s`\n\n````\n%s\n````\n\n", name, versions[name])
	}
	return b.String()
}

// recordMissingInputs records, as a condition on the run, the input types the stage declared that the item has not
// produced (ADR-0121 §3). It writes status only when the condition changes, so it never hot-loops. A run with every
// input delivered is left untouched.
func (r *AgentRunReconciler) recordMissingInputs(ctx context.Context, run *factoryv1alpha1.AgentRun, missing []string) error {
	if len(missing) == 0 {
		return nil
	}
	changed := meta.SetStatusCondition(&run.Status.Conditions, metav1.Condition{
		Type:               "Inputs",
		Status:             metav1.ConditionFalse,
		Reason:             "MissingInputs",
		Message:            "the stage declares input(s) the item has not produced: " + strings.Join(missing, ", "),
		ObservedGeneration: run.Generation,
	})
	if !changed {
		return nil
	}
	return r.Status().Update(ctx, run)
}

// tierName renders a model tier as `tier:<tier>` (the model proxy's convention, ADR-0116 §2); empty when neither the
// agent nor the run declares a tier.
func tierName(tier, fallback string) string {
	if tier == "" {
		tier = fallback
	}
	if tier == "" {
		return ""
	}
	return "tier:" + tier
}

// modeOrPrimary maps an Agent's declared mode to the OpenCode mode the run job carries; empty means primary (ADR-0118 §6).
func modeOrPrimary(mode string) string {
	if mode == "" {
		return "primary"
	}
	return mode
}

// resolveSubagents resolves the agents a run's agent may launch (ADR-0118 §6): every `subagent`/`all` Agent definition
// in the namespace except the selected agent itself, plus the union of the subagents' skill names. It needs the Catalog
// capability; without it (a hand-made resolver in a test) no subagents are delivered. A delivered subagent is
// materialized with `mode: subagent`.
func (r *AgentRunReconciler) resolveSubagents(ctx context.Context, run *factoryv1alpha1.AgentRun, selected string, budget int32) ([]runtimepkg.Agent, []string, error) {
	catalog, ok := r.Agents.(agent.Catalog)
	if !ok {
		return nil, nil, nil
	}
	all, err := catalog.List(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("list agents for run %s: %w", run.Name, err)
	}
	var out []runtimepkg.Agent
	var skillNames []string
	for _, a := range all {
		if a.Name == selected || (a.Mode != "subagent" && a.Mode != "all") {
			continue
		}
		out = append(out, runtimepkg.Agent{
			ID:     a.Name,
			System: a.Prompt,
			Mode:   "subagent",
			Steps:  int(budget),
			Tools:  a.Tools,
		})
		skillNames = append(skillNames, a.SkillRefs...)
	}
	return out, skillNames, nil
}

// mergeSkills unions two skill lists by id, keeping the first occurrence (the primary's skills take precedence).
func mergeSkills(a, b []runtimepkg.Skill) []runtimepkg.Skill {
	if len(b) == 0 {
		return a
	}
	seen := make(map[string]bool, len(a))
	for _, s := range a {
		seen[s.ID] = true
	}
	for _, s := range b {
		if !seen[s.ID] {
			a = append(a, s)
			seen[s.ID] = true
		}
	}
	return a
}

// localRefNames projects LocalRefs to their names, skipping an empty one.
func localRefNames(refs []factoryv1alpha1.LocalRef) []string {
	out := make([]string, 0, len(refs))
	for _, ref := range refs {
		if ref.Name != "" {
			out = append(out, ref.Name)
		}
	}
	return out
}

// secretsFor issues the run-scoped token; the provider key is never part of a run's secrets (ADR-0080 §4).
func (r *AgentRunReconciler) secretsFor(run *factoryv1alpha1.AgentRun) (runtimepkg.Secrets, error) {
	if r.Tokens == nil {
		return runtimepkg.Secrets{}, nil
	}
	ttl := time.Duration(run.Spec.TTLSeconds) * time.Second
	token, err := r.Tokens.Ensure(run.Name, tokens.Grant{TTL: ttl, Audience: tokens.AudienceRun})
	if err != nil {
		return runtimepkg.Secrets{}, err
	}
	return runtimepkg.Secrets{ModelToken: token, ToolToken: token}, nil
}

func (r *AgentRunReconciler) revoke(name string) {
	if r.Tokens != nil {
		r.Tokens.Revoke(name)
	}
}

func (r *AgentRunReconciler) setPhase(ctx context.Context, run *factoryv1alpha1.AgentRun, phase factoryv1alpha1.RunPhase, reason, message string) (ctrl.Result, error) {
	status := metav1.ConditionUnknown
	switch phase {
	case factoryv1alpha1.RunSucceeded:
		status = metav1.ConditionTrue
	case factoryv1alpha1.RunFailed:
		status = metav1.ConditionFalse
	}
	run.Status.Phase = phase
	run.Status.ObservedGeneration = run.Generation
	meta.SetStatusCondition(&run.Status.Conditions, metav1.Condition{
		Type:               "Ready",
		Status:             status,
		Reason:             reason,
		Message:            message,
		ObservedGeneration: run.Generation,
	})
	if err := r.Status().Update(ctx, run); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{}, nil
}

// fail records a factory/backend failure as an infrastructure-class stop (ADR-0178 §1).
func (r *AgentRunReconciler) fail(ctx context.Context, run *factoryv1alpha1.AgentRun, reason string, err error) (ctrl.Result, error) {
	return r.failClass(ctx, run, reason, factoryv1alpha1.FailureClassInfrastructure, err)
}

// failClass records a terminal failed run with its failure class beside the reason (ADR-0178 §1).
func (r *AgentRunReconciler) failClass(ctx context.Context, run *factoryv1alpha1.AgentRun, reason, class string, err error) (ctrl.Result, error) {
	logf.FromContext(ctx).Error(err, "reconcile failed", "agentrun", run.Name, "reason", reason)
	r.revoke(run.Name)
	run.Status.Phase = factoryv1alpha1.RunFailed
	run.Status.FailureClass = class
	run.Status.Message = err.Error()
	meta.SetStatusCondition(&run.Status.Conditions, metav1.Condition{
		Type:               "Ready",
		Status:             metav1.ConditionFalse,
		Reason:             reason,
		Message:            err.Error(),
		ObservedGeneration: run.Generation,
	})
	if uerr := r.Status().Update(ctx, run); uerr != nil {
		return ctrl.Result{}, uerr
	}
	// A terminal failure does not requeue.
	return ctrl.Result{}, nil
}

// resolveReadinessChecks delivers, to a run that produces a units-of-work manifest or a validation plan, the item's
// repositories' declared readiness checks as one `readiness-checks` input: `repository/check`, its command and what
// it proves (ADR-0147). An obligation must name one of these, or be manual.
func (r *AgentRunReconciler) resolveReadinessChecks(ctx context.Context, run *factoryv1alpha1.AgentRun) ([]runtimepkg.Input, error) {
	if r.Repositories == nil || !(contains(run.Spec.Outputs, "units-of-work") || contains(run.Spec.Outputs, "validation-plan")) {
		return nil, nil
	}
	var item factoryv1alpha1.WorkItem
	if err := r.Get(ctx, client.ObjectKey{Namespace: run.Namespace, Name: run.Spec.WorkItemRef.Name}, &item); err != nil {
		return nil, client.IgnoreNotFound(err)
	}
	var b strings.Builder
	b.WriteString("# Declared readiness checks\n\n")
	b.WriteString("A Unit obligation must name only these `repository/check` identities, or be `manual: { reviewFocus, review }` ")
	b.WriteString("when a human verifies it (it must then match a `manualReview` entry of the validation plan). ")
	b.WriteString("`publish_artifact` refuses any other check.\n")
	for _, ref := range item.Spec.RepositoryRefs {
		repo, err := r.Repositories.Resolve(ctx, ref.Name)
		if err != nil {
			return nil, err
		}
		fmt.Fprintf(&b, "\n## %s\n\n", ref.Name)
		names := make([]string, 0, len(repo.Checks))
		for n := range repo.Checks {
			names = append(names, n)
		}
		sort.Strings(names)
		if len(names) == 0 {
			b.WriteString("_No checks declared: every obligation on this repository must be manual._\n")
		}
		for _, n := range names {
			c := repo.Checks[n]
			fmt.Fprintf(&b, "- `%s/%s` — `%s`", ref.Name, n, firstLine(c.Command))
			if c.Description != "" {
				fmt.Fprintf(&b, " — %s", c.Description)
			}
			b.WriteString("\n")
		}
	}
	return []runtimepkg.Input{{
		Type:        "readiness-checks",
		Description: "The item's repositories' declared readiness checks; obligations must name these or be manual.",
		Content:     b.String(),
	}}, nil
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	if len(line) > 120 {
		return line[:117] + "..."
	}
	return line
}

// resolveReviewObligations delivers, to a run that produces a code-review-report, the item's manual obligations with
// their manual reviews and criteria as one `review-obligations` input; the review must assess each (ADR-0153).
func (r *AgentRunReconciler) resolveReviewObligations(ctx context.Context, run *factoryv1alpha1.AgentRun) ([]runtimepkg.Input, error) {
	if !contains(run.Spec.Outputs, "code-review-report") {
		return nil, nil
	}
	var list factoryv1alpha1.ArtifactList
	if err := r.List(ctx, &list, client.InNamespace(run.Namespace)); err != nil {
		return nil, err
	}
	items := obligations.ForItem(list.Items, run.Spec.WorkItemRef.Name)
	if len(items) == 0 {
		return nil, nil
	}
	return []runtimepkg.Input{{
		Type:        "review-obligations",
		Description: "The item's manual obligations; assess each one in the code-review-report's obligations.",
		Content:     obligations.RenderInput(items),
	}}, nil
}

// ChangeSummarizer summarizes a base..head change without reading any content (ADR-0153).
type ChangeSummarizer interface {
	Summarize(ctx context.Context, base, head string) (ingest.Change, error)
}

// changeSummary is the run's change summary, or nil when there is nothing to summarize (a summary is informational:
// failing to compute it never fails the run).
func (r *AgentRunReconciler) changeSummary(ctx context.Context, base, head string) *factoryv1alpha1.ChangeSummary {
	if r.Changes == nil || head == "" || base == "" {
		return nil
	}
	c, err := r.Changes.Summarize(ctx, base, head)
	if err != nil {
		logf.FromContext(ctx).Error(err, "could not summarize a run's change", "base", base, "head", head)
		return nil
	}
	return &factoryv1alpha1.ChangeSummary{Files: c.Files, Added: c.Added, Deleted: c.Deleted, Paths: c.Paths, Truncated: c.Truncated}
}

// ModelDiversityUnmetReason is the Warning event a run whose model-family constraint could not be met emits.
const ModelDiversityUnmetReason = "ModelDiversityUnmet"

// ModelUnreachableReason is the Warning event a run emits for each candidate its pool dropped because the provider's
// model catalog says the proxy cannot call the model (ADR-0189 §2); emitted when the run's model is chosen, so once
// per run, and the recorder aggregates repeats.
const ModelUnreachableReason = "ModelUnreachable"

// ModelCatalogUnavailableReason is the Warning event a run emits when a provider's model catalog could not be read and
// its candidates were kept unchecked (ADR-0189 §2, fail open).
const ModelCatalogUnavailableReason = "ModelCatalogUnavailable"

// warnPool raises the pool's drops and catalog failures as Warnings on the run being selected for.
func (r *AgentRunReconciler) warnPool(run *factoryv1alpha1.AgentRun, res modelselect.PoolResult) {
	if r.Events == nil {
		return
	}
	for _, d := range res.Dropped {
		if d.Detail != "" {
			r.Events.Eventf(run, "Warning", ModelUnreachableReason, "model provider %s lists model %s but refused it to the factory (%s); candidate dropped",
				d.Candidate.Provider, d.Candidate.Model, d.Detail)
			continue
		}
		if !d.Listed {
			r.Events.Eventf(run, "Warning", ModelUnreachableReason, "model provider %s does not list model %s in its catalog; candidate dropped",
				d.Candidate.Provider, d.Candidate.Model)
			continue
		}
		r.Events.Eventf(run, "Warning", ModelUnreachableReason, "model provider %s serves model %s only through [%s], which the model proxy does not call; candidate dropped",
			d.Candidate.Provider, d.Candidate.Model, strings.Join(d.APIs, ", "))
	}
	for _, e := range res.CatalogErrors {
		if e.Model != "" {
			r.Events.Eventf(run, "Warning", ModelCatalogUnavailableReason, "reachability probe of model %s at provider %s failed (%v); the candidate was kept", e.Model, e.Provider, e.Err)
			continue
		}
		r.Events.Eventf(run, "Warning", ModelCatalogUnavailableReason, "model catalog of provider %s unavailable (%v); its candidates were kept unchecked", e.Provider, e.Err)
	}
}

// ModelPoolUnavailableReason is the Warning event a run whose tier has no usable candidate pool emits.
const ModelPoolUnavailableReason = "ModelPoolUnavailable"

// chooseModel selects the run's model from its tier's pool under its family constraint and records it on status, once.
// A run that already started, has a model, names no tier (an agentModels pin, ADR-0028), or has no pool keeps going
// unchanged — such a run has no status.model, so a later differFrom cannot avoid its family; an unmet constraint is
// a Warning, never a block.
func (r *AgentRunReconciler) chooseModel(ctx context.Context, run *factoryv1alpha1.AgentRun, requested string) error {
	tier, ok := strings.CutPrefix(requested, "tier:")
	if r.ModelPool == nil || r.ModelSelector == nil || !ok || run.Status.Phase != "" || run.Status.Model != nil {
		return nil
	}
	res, err := r.ModelPool.Candidates(ctx, tier)
	r.warnPool(run, res)
	pool := res.Candidates
	if err != nil || len(pool) == 0 {
		// The run still starts and the proxy resolves its tier; the missing choice is visible as a Warning.
		if r.Events != nil {
			r.Events.Eventf(run, "Warning", ModelPoolUnavailableReason, "no model pool for tier %q: %v; the proxy resolves the tier", tier, err)
		}
		return nil
	}
	var c modelselect.Constraint
	if sel := run.Spec.ModelSelection; sel != nil {
		c = modelselect.Constraint{Avoid: sel.AvoidFamilies, Spread: sel.Spread, Slot: int(sel.Slot), Family: sel.Family, Families: sel.Families}
	}
	choice := r.ModelSelector.Select(pool, c)
	reason := choice.Reason
	if sel := run.Spec.ModelSelection; sel != nil && len(sel.DifferFrom) > 0 && reason != "" {
		reason += " (differFrom " + strings.Join(sel.DifferFrom, ", ") + ")"
	}
	if choice.Diversity == modelselect.Unmet && len(res.Dropped) > 0 {
		var gone []string
		for _, d := range res.Dropped {
			gone = append(gone, fmt.Sprintf("%s/%s (%s)", d.Candidate.Provider, d.Candidate.Model, d.Candidate.Family))
		}
		reason += "; unreachable through the proxy: " + strings.Join(gone, ", ")
	}
	run.Status.Model = &factoryv1alpha1.RunModel{Provider: choice.Candidate.Provider, Model: choice.Candidate.Model,
		Family: choice.Candidate.Family, Tier: tier, API: choice.Candidate.API, Diversity: factoryv1alpha1.ModelDiversity(choice.Diversity), Reason: reason}
	if err := r.Status().Update(ctx, run); err != nil {
		return err
	}
	if choice.Diversity == modelselect.Unmet && r.Events != nil {
		r.Events.Event(run, "Warning", ModelDiversityUnmetReason, reason)
	}
	return nil
}

// runtimeIsolation carries a profile's isolation class into the run job; nil when it declares none (the default).
func runtimeIsolation(iso sandboxprofile.Isolation) *runtimepkg.SandboxIsolation {
	if iso.Class == "" && iso.RuntimeClassName == "" {
		return nil
	}
	return &runtimepkg.SandboxIsolation{Class: iso.Class, RuntimeClassName: iso.RuntimeClassName}
}

// branchInputDescription describes one branch output delivered to a judge; an each-family run names the id the judge
// cites and its family (ADR-0207).
func branchInputDescription(o fanout.Output, step string) string {
	if o.ID != o.Branch {
		return fmt.Sprintf("the %q branch's output of fan-out step %q on model family %q; cite it as branch %q", o.Branch, step, o.Family, o.ID)
	}
	return fmt.Sprintf("the %q branch's output of fan-out step %q", o.Branch, step)
}
