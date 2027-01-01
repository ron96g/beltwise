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
	"slices"
	"strconv"
	"strings"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
	"github.com/ron96g/beltwise/controlplane/internal/fanout"
	"github.com/ron96g/beltwise/controlplane/internal/gate"
	"github.com/ron96g/beltwise/controlplane/internal/loop"
	"github.com/ron96g/beltwise/controlplane/internal/modelselect"
	"github.com/ron96g/beltwise/controlplane/internal/outbox"
	"github.com/ron96g/beltwise/controlplane/internal/ownership"
	"github.com/ron96g/beltwise/controlplane/internal/publish"
	"github.com/ron96g/beltwise/controlplane/internal/repository"
	"github.com/ron96g/beltwise/controlplane/internal/source"
	"github.com/ron96g/beltwise/controlplane/internal/transcript"
	"github.com/ron96g/beltwise/controlplane/internal/watch"
	"github.com/ron96g/beltwise/controlplane/internal/workflow"
)

// WorkItemReconciler drives a WorkItem through its workflow: it compiles the workflow, advances stages, creates the
// durable children (AgentRun, Approval, Clarification) and suspends at gates. Level-triggered and idempotent: children
// have deterministic names, so re-reconciling creates no duplicates (AGENTS.md rule 6).
type WorkItemReconciler struct {
	client.Client
	Scheme *runtime.Scheme
	// Outbox enqueues outbound effects (the questions comment); nil disables write-back to a synced item's source.
	Outbox outbox.Outbox
	// Sources resolves a synced item's Source definition; nil disables write-back.
	Sources source.Resolver
	// Gates is the gate evaluator registry (rule 4): a gate's type is resolved to the engine's behaviour through it, so
	// a new gate type needs no core edit. nil means the built-in registry.
	Gates *gate.Registry
	// Publish is the publish-effect registry (rule 4, ADR-0129 §1): a stage's publish effect type is resolved to its
	// Effect through it, so a new effect needs no core edit. nil means the built-in registry.
	Publish *publish.Registry
	// Events records the engine's notable decisions (an ignored restart) as Kubernetes Events; nil records none.
	Events record.EventRecorder
	// Repositories resolves the item's Repository definitions, so a Unit manifest's readiness-check identities can be
	// validated against the repositories (and the checks) the item actually has (ADR-0114 §3). nil disables that rule
	// (a hand-made reconciler in a test).
	Repositories repository.Resolver
	// CheckLogs reads a check's full live log for the check-failures feedback (ADR-0156); optional (the evidence is
	// used otherwise).
	CheckLogs transcript.Reader
	// APIReader is the uncached reader used to confirm a suspected missing child before a stall is acted on
	// (ADR-0178 §3): an informer lag must never turn a live child into a stall. Optional; nil falls back to Client.
	APIReader client.Reader
	// Watchers resolves a `watch` gate's watcher by gate type (ADR-0161); nil means no watch gate can be passed.
	Watchers *watch.Registry
	// WatchInterval is how often a waiting watch gate re-observes; zero means two minutes.
	WatchInterval time.Duration
	// BranchSources resolves a fan-out step's branch source (rule 4, ADR-0170); nil means the built-in registry.
	BranchSources *fanout.Registry
	// ModelPool expands an each-family fan-out over the tier's usable families (ADR-0207); nil expands over none (every
	// branch runs once).
	ModelPool modelselect.Pool
	// MaxConcurrentBranches caps the unfinished fan-out branch runs in the item's namespace (ADR-0170 §2); 0 is no cap.
	MaxConcurrentBranches int
}

// +kubebuilder:rbac:groups=factory.ai-dlc.io,resources=workitems,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=factory.ai-dlc.io,resources=workitems/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=factory.ai-dlc.io,resources=agentruns,verbs=get;list;watch;create;update;patch
// +kubebuilder:rbac:groups=factory.ai-dlc.io,resources=approvals,verbs=get;list;watch;create;update;patch
// +kubebuilder:rbac:groups=factory.ai-dlc.io,resources=clarifications,verbs=get;list;watch;create;update;patch
// +kubebuilder:rbac:groups="",resources=events,verbs=create;patch
// +kubebuilder:rbac:groups=factory.ai-dlc.io,resources=workflows,verbs=get;list;watch
// +kubebuilder:rbac:groups=factory.ai-dlc.io,resources=sources,verbs=get;list;watch
// +kubebuilder:rbac:groups=factory.ai-dlc.io,resources=workspaces,verbs=get;list;watch;create
// +kubebuilder:rbac:groups=factory.ai-dlc.io,resources=checkruns,verbs=get;list;watch;create;update;patch
// +kubebuilder:rbac:groups=factory.ai-dlc.io,resources=artifacts,verbs=get;list;watch;create;update;patch
// +kubebuilder:rbac:groups=factory.ai-dlc.io,resources=feedbacks,verbs=get;list;watch
// +kubebuilder:rbac:groups=factory.ai-dlc.io,resources=explanations,verbs=get;list;watch;create
// +kubebuilder:rbac:groups=factory.ai-dlc.io,resources=explanations/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=factory.ai-dlc.io,resources=repositories,verbs=get;list;watch
// +kubebuilder:rbac:groups=factory.ai-dlc.io,resources=outboxmessages,verbs=get;list;watch;create;update;patch

// Reconcile advances the item one step: it enters the first stage, then handles the current stage.
func (r *WorkItemReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var item factoryv1.WorkItem
	if err := r.Get(ctx, req.NamespacedName, &item); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	// Every work item has its intent as the `signal` artifact (ADR-0121 §1): the entry artifact its workflow's first
	// stage reads. Ensure it before anything else, so the item's intent is recorded even when its workflow is broken.
	if err := r.ensureSignalArtifact(ctx, &item); err != nil {
		return ctrl.Result{}, err
	}
	if err := r.supersedeAskOutputs(ctx, &item); err != nil {
		return ctrl.Result{}, err
	}
	if err := r.supersedeUnitReviews(ctx, &item); err != nil {
		return ctrl.Result{}, err
	}
	// The audited ownership history is derived from spec.owner by the controller (ADR-0220 §2).
	if recorded, err := r.syncOwnerHistory(ctx, &item); err != nil {
		return ctrl.Result{}, err
	} else if recorded {
		return ctrl.Result{Requeue: true}, nil
	}
	// A restart is handled before the terminal check, so it revives a Failed (or Done/Closed) item (ADR-0133).
	if restartPending(&item) {
		return r.restart(ctx, &item)
	}
	// A human's Retry of one Unit or one failed step (ADR-0178 §2) is handled once per id, like restart.
	if retryPending(&item) {
		return r.handleRetry(ctx, &item)
	}
	// A failed publication blocks the item — even a finished one — until a human restarts it (ADR-0161 §7).
	if failed, err := r.failedPublication(ctx, &item); err != nil || failed != nil {
		if err != nil {
			return ctrl.Result{}, err
		}
		return r.blockOnPublication(ctx, &item, failed)
	}
	switch item.Status.Phase {
	case phaseDone, phaseClosed, phaseFailed:
		return ctrl.Result{}, nil
	}

	compiled, err := r.compile(ctx, &item)
	if err != nil {
		return r.fail(ctx, &item, err)
	}

	// The item's code state must be pinned before any run starts (ADR-0102 §3). Items with no repositoryRefs skip this
	// entirely, so M2 items keep working.
	ready, wait, failMsg, err := r.ensureWorkspaces(ctx, &item)
	if err != nil {
		return ctrl.Result{}, err
	}
	if failMsg != "" {
		return r.fail(ctx, &item, errors.New(failMsg))
	}
	if wait {
		item.Status.Phase = phaseRunning
		item.Status.Message = "waiting for the code state"
		return r.updateStatus(ctx, &item)
	}

	if item.Status.Stage == "" {
		return r.enterStage(ctx, &item, compiled.First(), "")
	}

	stage, ok := compiled.Get(item.Status.Stage)
	if !ok {
		return r.fail(ctx, &item, fmt.Errorf("stage %q is not in the workflow", item.Status.Stage))
	}

	// A stage whose required inputs are unavailable is not run: the item follows the requirement's route (ADR-0196 §7).
	if skip, err := r.unmetRequirement(ctx, &item, stage); err != nil {
		return ctrl.Result{}, err
	} else if skip {
		return r.skipStage(ctx, &item, stage)
	}

	// Never stall (ADR-0178 §3): an item that is visibly waiting on nothing pending is classified and acted on before
	// the stage handler waits again.
	if res, handled, err := r.checkStall(ctx, &item, compiled, stage); err != nil || handled {
		return res, err
	}

	// The Unit-implementing stage implements the plan's Units one at a time (ADR-0114 §2).
	if compiled.IsUnitStage(stage.Name) {
		return r.reconcileUnitStage(ctx, &item, compiled, stage, ready)
	}

	// A stage runs its own work first — its ordered steps (ADR-0117 §3) or its agent — and only then applies its gate.
	// That is what makes a `steps`+`human-approval` stage run its steps before it suspends and a `steps`+`check` stage
	// run its check after them, instead of the gate pre-empting (or silently ending) the stage's work.
	if len(stage.Steps) > 0 {
		return r.reconcileStepStage(ctx, &item, compiled, stage, ready)
	}
	if stage.AgentRef != nil {
		return r.reconcileAgentStage(ctx, &item, compiled, stage, ready)
	}
	// A bare stage (no steps, no agent) applies its gate directly.
	outcome := "pass"
	if stage.GateBehaviour == gate.Decision {
		outcome = item.Status.LastOutcome
	}
	return r.applyGate(ctx, &item, compiled, stage, outcome)
}

// applyGate applies a stage's gate after its own work (its agent run or its steps) has succeeded. It dispatches on the
// gate's behaviour, never on its type (rule 4): an approval-like gate suspends the item durably, a check gate runs the
// named check against the candidate commit, and any other gate (or none) routes on the outcome through advance (which
// also honours a stage loop). It is the single hand-off from a stage's work to its gate, so every stage kind treats its
// gate the same way and a gate can never pre-empt the work or end the item silently.
func (r *WorkItemReconciler) applyGate(ctx context.Context, item *factoryv1.WorkItem, compiled *workflow.Compiled, stage workflow.Stage, outcome string) (ctrl.Result, error) {
	// A stage's publish effects run once the stage's work has succeeded and its gate has passed (ADR-0117 §5, ADR-0129
	// §1). An approval gate defers them to the human's decision (reconcileApproval), so a rejected stage publishes
	// nothing; any other gate enqueues them here, before it routes.
	if stage.Publish != nil && len(stage.Publish.Effects) > 0 && stage.GateBehaviour != gate.Approval {
		if err := r.ensurePublish(ctx, item, stage); err != nil {
			return r.fail(ctx, item, err)
		}
	}
	// A stage's loop takes precedence over its gate (ADR-0117 §4): when the stage's work reports the loop's outcome, the
	// item returns to the loop's stage, bounded — a review loop is resolved before a human is ever asked to decide.
	if loop.Fires(stage.Loop, "outcome", outcome) {
		return r.loop(ctx, item, compiled, stage.Name, stage.Loop, "the step reported "+outcome)
	}
	switch stage.GateBehaviour {
	case gate.Approval:
		return r.reconcileApproval(ctx, item, compiled, stage)
	case gate.Watch:
		return r.reconcileWatch(ctx, item, compiled, stage)
	case gate.Check:
		// A check gate with no named check has nothing to run: it advances like an automated gate.
		if stage.Gate != nil && stage.Gate.Check != "" {
			return r.reconcileCheckStage(ctx, item, compiled, stage)
		}
	}
	return r.advance(ctx, item, compiled, stage.Name, outcome)
}

// ensurePublish enqueues a stage's publish effects (ADR-0129 §1). Each effect is a registered type; the engine builds
// the standard OutboxMessage (a deterministic key per item/stage/effect/round, the namespace, the source, the external
// id and the owner) and the effect supplies the action and payload. The outbox delivers it through the handler registry
// (rule 7); the engine never calls a connector itself. Re-reconciling enqueues nothing new (rule 6). A publish stage
// with no wired outbox, or an effect with no registered implementation, is a visible failure, never a silent no-op.
func (r *WorkItemReconciler) ensurePublish(ctx context.Context, item *factoryv1.WorkItem, stage workflow.Stage) error {
	if r.Outbox == nil {
		return fmt.Errorf("publish stage %q has no outbox wired", stage.Name)
	}
	for i, eff := range stage.Publish.Effects {
		if err := r.ensureEffect(ctx, item, stage, eff, i); err != nil {
			return err
		}
	}
	return nil
}

// ensureEffect enqueues one publish effect. An effect that names a `reviewStage` is enqueued only after that stage's
// human gate approved (ADR-0084); an effect that names an `artifactRef` publishes the item's newest non-superseded
// artifact of that type. The effect builds the action and payload; the engine fills the standard envelope.
func (r *WorkItemReconciler) ensureEffect(ctx context.Context, item *factoryv1.WorkItem, stage workflow.Stage, eff factoryv1.PublishEffectSpec, index int) error {
	effect, ok := r.publishRegistry().Get(eff.Type)
	if !ok {
		return fmt.Errorf("publish stage %q has effect type %q, which has no registered implementation", stage.Name, eff.Type)
	}
	// An effect behind a review stage waits for the human's approval; before it, enqueue nothing (ADR-0084).
	if eff.ReviewStage != "" {
		approved, err := r.reviewApproved(ctx, item, eff.ReviewStage)
		if err != nil {
			return err
		}
		if !approved {
			return nil
		}
	}
	// An artifactRef effect publishes a typed artifact; resolve the item's newest non-superseded one.
	var artifact *factoryv1.Artifact
	if eff.ArtifactRef != "" {
		var list factoryv1.ArtifactList
		if err := r.List(ctx, &list, client.InNamespace(item.Namespace)); err != nil {
			return err
		}
		artifact = newestArtifact(list.Items, item.Name, eff.ArtifactRef)
	}
	checklist, err := r.reviewerChecklist(ctx, item)
	if err != nil {
		return err
	}
	req := publish.Request{Item: item, Stage: stage.Name, Effect: eff, Artifact: artifact, Checklist: checklist}
	// An Expander yields one message per target, each with its own round-independent key (ADR-0161).
	if expander, ok := effect.(publish.Expander); ok {
		msgs, err := expander.BuildAll(ctx, req)
		if err != nil {
			return err
		}
		for _, msg := range msgs {
			if err := r.enqueueEffect(ctx, item, stage, eff, msg, item.Name+"-"+msg.Key); err != nil {
				return err
			}
		}
		return nil
	}
	msg, err := effect.Build(ctx, req)
	if err != nil {
		return err
	}
	// The effect type and its index in the stage are part of the deterministic key, so two effects of the same type
	// in one stage do not collide. The type may be camelCase (pullRequest, prReview), so it is DNS-sanitized: a
	// Kubernetes resource name is lower-case only.
	return r.enqueueEffect(ctx, item, stage, eff, msg, fmt.Sprintf("%s-%s-%s-%d-publish-r%d", item.Name, stage.Name, dnsName(eff.Type), index, item.Status.Round))
}

// enqueueEffect fills the standard envelope of an effect's message and enqueues it under key.
func (r *WorkItemReconciler) enqueueEffect(ctx context.Context, item *factoryv1.WorkItem, stage workflow.Stage, eff factoryv1.PublishEffectSpec, msg publish.Message, key string) error {
	source := msg.TargetSource
	if source == "" {
		source = item.Spec.SourceRef.Name
	}
	if source == "" {
		return fmt.Errorf("publish stage %q effect %q has no source to publish to", stage.Name, eff.Type)
	}
	owner := ownerRef(item)
	return r.Outbox.Enqueue(ctx, outbox.Message{
		Key:        key,
		Namespace:  item.Namespace,
		Source:     source,
		ExternalID: externalID(item),
		Action:     msg.Action,
		Payload:    msg.Payload,
		Stage:      stage.Name,
		Owner:      &owner,
	})
}

// reviewApproved reports whether the item has an Approval at the named stage that a human approved (ADR-0084): an
// effect that names a reviewStage is enqueued only once its gate approved. It reads spec.decision (the human's input,
// rule 5), the same field the approval path reads.
func (r *WorkItemReconciler) reviewApproved(ctx context.Context, item *factoryv1.WorkItem, stage string) (bool, error) {
	var approvals factoryv1.ApprovalList
	if err := r.List(ctx, &approvals, client.InNamespace(item.Namespace)); err != nil {
		return false, err
	}
	// Only the newest live approval of the stage counts (its stage-visit round): an earlier round's approval is a
	// human record kept as history, never authority for a fresh visit (ADR-0178 §2).
	var newest *factoryv1.Approval
	for i := range approvals.Items {
		a := &approvals.Items[i]
		if a.Spec.WorkItemRef.Name != item.Name || a.Spec.Stage != stage || factoryv1.IsSuperseded(a.Labels) {
			continue
		}
		if newest == nil || nameRound(a.Name) > nameRound(newest.Name) ||
			(nameRound(a.Name) == nameRound(newest.Name) && a.Name > newest.Name) {
			newest = a
		}
	}
	return newest != nil && newest.Spec.Decision == "approve", nil
}

// externalID is the item's id in its source (e.g. its issue or change request number), or its name for a hand-made item.
func externalID(item *factoryv1.WorkItem) string {
	if item.Spec.ExternalRef != nil && item.Spec.ExternalRef.ID != "" {
		return item.Spec.ExternalRef.ID
	}
	return item.Name
}

// runAction is what the engine does with a finished AgentRun at a stage or step.
type runAction int

const (
	// runWait means the run is still in progress: the item waits.
	runWait runAction = iota
	// runSucceeded means the run succeeded: its result is recorded on the item.
	runSucceeded
	// runFailed means the run failed: the item fails.
	runFailed
)

// applyRunResult folds a finished run's terminal status onto the item and reports what the caller must do. A failed run
// fails the item (phase and message set here); a succeeded run records its outcome as the item's last outcome and its
// ingested commit as the candidate a later run starts from (ADR-0103 §3, ADR-0127); anything else means "keep waiting".
// It is shared by the agent-stage and step-stage paths so the two cannot drift (rule 20).
func applyRunResult(item *factoryv1.WorkItem, run *factoryv1.AgentRun) (action runAction, outcome string, questions []string) {
	switch run.Status.Phase {
	case factoryv1.RunFailed:
		item.Status.Phase = phaseFailed
		item.Status.Message = runFailureMessage(run)
		return runFailed, "", nil
	case factoryv1.RunSucceeded:
		if run.Status.Result != nil {
			outcome = run.Status.Result.Outcome
			questions = run.Status.Result.Questions
		}
		item.Status.LastOutcome = outcome
		// The run's ingested commit is the item's candidate; a later run starts from it and a check gate verifies it
		// (ADR-0103 §3, ADR-0127).
		recordRunExport(item, run)
		return runSucceeded, outcome, questions
	default:
		return runWait, "", nil
	}
}

// runFailureMessage names the failed run and its reason (its message, else its Ready condition's), so the item's own
// status says which child failed and why (ADR-0133 §6).
func runFailureMessage(run *factoryv1.AgentRun) string {
	msg := run.Status.Message
	if msg == "" {
		if c := meta.FindStatusCondition(run.Status.Conditions, "Ready"); c != nil {
			msg = c.Message
		}
	}
	if msg == "" {
		msg = "failed"
	}
	return fmt.Sprintf("agent run %s failed: %s", run.Name, msg)
}

// recordRunExport folds a finished run's ingested commit onto the item as its candidate (ADR-0103 §3, ADR-0127 §1): the
// newest code state an implementing run produced, so a later run starts from it. A run that exported nothing (a review
// that only read) leaves the candidate unchanged. It is shared by the agent-stage, step-stage and unit-stage paths, so
// every run kind records its export the same way (rule 20) — the unit stage's omission left every later run on the
// pinned base (ADR-0127).
//
// The candidate only moves forward (ADR-0179 §1): an export is folded only when its run started from the current
// candidate (the run's recorded start commit), so a stale export — a run of an earlier round, or one that started from an
// older candidate — never resets it and drops later work. A run without a recorded start commit (a hand-made run) and an
// item without a candidate fold as before.
func recordRunExport(item *factoryv1.WorkItem, run *factoryv1.AgentRun) {
	if run.Status.ExportRef == "" {
		return
	}
	if item.Status.CandidateCommit != "" && run.Status.BaseCommit != "" && run.Status.BaseCommit != item.Status.CandidateCommit {
		return
	}
	item.Status.CandidateCommit = run.Status.ExportRef
}

// SetupWithManager sets up the controller with the Manager.
func (r *WorkItemReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&factoryv1.WorkItem{}).
		Owns(&factoryv1.AgentRun{}).
		Owns(&factoryv1.Approval{}).
		Owns(&factoryv1.Clarification{}).
		Owns(&factoryv1.Workspace{}).
		Owns(&factoryv1.CheckRun{}).
		Owns(&factoryv1.Artifact{}).
		Owns(&factoryv1.Feedback{}).
		// A delivered publish records the item's pull request at its watch gate (ADR-0161).
		Owns(&factoryv1.OutboxMessage{}).
		Named("workitem").
		Complete(r)
}

func (r *WorkItemReconciler) compile(ctx context.Context, item *factoryv1.WorkItem) (*workflow.Compiled, error) {
	if item.Spec.WorkflowRef == nil {
		return nil, fmt.Errorf("work item %q has no workflowRef", item.Name)
	}
	var wf factoryv1.Workflow
	key := types.NamespacedName{Namespace: item.Namespace, Name: item.Spec.WorkflowRef.Name}
	if err := r.Get(ctx, key, &wf); err != nil {
		return nil, fmt.Errorf("load workflow %q: %w", item.Spec.WorkflowRef.Name, err)
	}
	return workflow.CompileWith(&wf, r.gateRegistry(), r.publishRegistry(), r.branchSources())
}

// gateRegistry is the gate evaluator registry (rule 4); nil means the built-in registry.
func (r *WorkItemReconciler) gateRegistry() *gate.Registry {
	if r.Gates != nil {
		return r.Gates
	}
	return gate.Default()
}

// publishRegistry is the publish-effect registry (rule 4); nil means the built-in registry.
func (r *WorkItemReconciler) publishRegistry() *publish.Registry {
	if r.Publish != nil {
		return r.Publish
	}
	return publish.Default()
}

func (r *WorkItemReconciler) reconcileAgentStage(ctx context.Context, item *factoryv1.WorkItem, compiled *workflow.Compiled, stage workflow.Stage, ready []factoryv1.Workspace) (ctrl.Result, error) {
	run, err := r.currentRunFor(ctx, item, stage.Name, stage.Name, "")
	if err != nil {
		return ctrl.Result{}, err
	}
	if run == nil {
		name := attemptBaseNameFor(item, stage, stage.Name, stage.Name, "", strconv.Itoa(int(item.Status.Round)))
		run = &factoryv1.AgentRun{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: item.Namespace, Labels: runLabels(item), OwnerReferences: []metav1.OwnerReference{ownerRef(item)}},
			Spec: factoryv1.AgentRunSpec{
				WorkItemRef: factoryv1.LocalRef{Name: item.Name, Namespace: item.Namespace},
				AgentRef:    deref(stage.AgentRef),
				Stage:       stage.Name,
				Step:        stage.Name,
				Inputs:      stage.Inputs,
				Task:        stageTask(stage.Name, stage.Outputs),
				Outputs:     stage.Outputs,
				Seeds:       seedsFor(ready),
				// The budget is left unset: the agent's own `maxSteps` (or the factory default) applies (ADR-0118 §2).
				TTLSeconds: 900,
			},
		}
		if err := r.Create(ctx, run); err != nil && !apierrors.IsAlreadyExists(err) {
			return ctrl.Result{}, err
		}
		item.Status.Phase = phaseRunning
		item.Status.Message = "agent run started"
		setWaiting(item, "agent", stage.Name, stage.Name, "")
		return r.updateStatus(ctx, item)
	}
	if run.Status.Phase == factoryv1.RunFailed {
		if class := runFailureClass(run); class != "" {
			return r.recoverRunFailure(ctx, item, compiled, stage, run, ready, unitRedo{})
		}
	}
	// A succeeded run without its declared output is an incomplete attempt: classified agent and retried (or blocked
	// when the attempts are used up), never advanced as a success over the missing output (ADR-0176 §3, ADR-0178 §1).
	if run.Status.Phase == factoryv1.RunSucceeded && incompleteRun(run) && run.Spec.FanOut == nil {
		if item.Status.Phase == phaseBlocked {
			return ctrl.Result{}, nil
		}
		return r.recoverRunFailure(ctx, item, compiled, stage, run, ready, unitRedo{})
	}
	action, outcome, questions := applyRunResult(item, run)
	switch action {
	case runFailed:
		return r.updateStatus(ctx, item)
	case runWait:
		item.Status.Phase = phaseRunning
		item.Status.Message = "waiting for the agent run"
		setWaiting(item, "agent", stage.Name, stage.Name, "")
		return r.updateStatus(ctx, item)
	}
	if len(questions) > 0 {
		return r.reconcileClarification(ctx, item, compiled, stage, questions)
	}
	return r.applyGate(ctx, item, compiled, stage, outcome)
}

// reconcileStepStage runs a stage's ordered steps one at a time, each as its own AgentRun (ADR-0117 §3). It finds the
// first step without a terminal run at the current round, starts it, and waits; once every step has succeeded it applies
// the stage's gate (a human-approval gate suspends, a check gate runs, any other gate or a loop routes on the last
// step's outcome). Deterministic names per (item, stage, step, round) keep it idempotent (rule 6), so a restart
// re-derives the same state.
func (r *WorkItemReconciler) reconcileStepStage(ctx context.Context, item *factoryv1.WorkItem, compiled *workflow.Compiled, stage workflow.Stage, ready []factoryv1.Workspace) (ctrl.Result, error) {
	lastOutcome := ""
	// After a step restart (ADR-0138) the steps before status.startStep are not re-run: each reuses its latest live
	// run (its outcome and its artifacts stay current). A step with no live run is run as usual.
	kept := stage.Name == item.Status.Stage && item.Status.StartStep != ""
	for _, step := range stage.Steps {
		if kept && step.Name == item.Status.StartStep {
			kept = false
		}
		if step.FanOut != nil {
			// A fan-out step (ADR-0170): its branches run in parallel; it is done when all are terminal. A kept fan-out
			// step (a restart from a later step) reuses its newest live round.
			res, done, err := r.reconcileFanOut(ctx, item, stage, step, ready, kept)
			if err != nil || !done {
				return res, err
			}
			continue
		}
		if kept {
			prior, err := r.latestLiveStepRun(ctx, item, stage.Name, step.Name)
			if err != nil {
				return ctrl.Result{}, err
			}
			if prior != nil && prior.Status.Phase == factoryv1.RunSucceeded && !incompleteRun(prior) {
				if prior.Status.Result != nil {
					lastOutcome = prior.Status.Result.Outcome
				}
				continue
			}
		}
		run, err := r.currentRunFor(ctx, item, stage.Name, step.Name, "")
		if err != nil {
			return ctrl.Result{}, err
		}
		if run == nil {
			newRun := newStepRun(item, stage, step, ready)
			newRun.Name = attemptBaseNameFor(item, stage, stage.Name, step.Name, "", strconv.Itoa(int(item.Status.Round)))
			if newRun.Spec.ModelSelection, err = r.modelSelection(ctx, item, step, 0, "", nil); err != nil {
				return ctrl.Result{}, err
			}
			if err := r.Create(ctx, &newRun); err != nil && !apierrors.IsAlreadyExists(err) {
				return ctrl.Result{}, err
			}
			item.Status.Phase = phaseRunning
			item.Status.Message = fmt.Sprintf("step %s started", step.Name)
			setWaiting(item, "step", stage.Name, step.Name, "")
			return r.updateStatus(ctx, item)
		}
		if run.Status.Phase == factoryv1.RunFailed {
			if class := runFailureClass(run); class != "" {
				return r.recoverRunFailure(ctx, item, compiled, stage, run, ready, unitRedo{})
			}
		}
		if run.Status.Phase == factoryv1.RunSucceeded && incompleteRun(run) && run.Spec.FanOut == nil {
			if item.Status.Phase == phaseBlocked {
				return ctrl.Result{}, nil
			}
			return r.recoverRunFailure(ctx, item, compiled, stage, run, ready, unitRedo{})
		}
		action, outcome, questions := applyRunResult(item, run)
		switch action {
		case runFailed:
			return r.updateStatus(ctx, item)
		case runWait:
			item.Status.Phase = phaseRunning
			item.Status.Message = fmt.Sprintf("waiting for step %s", step.Name)
			setWaiting(item, "step", stage.Name, step.Name, "")
			return r.updateStatus(ctx, item)
		}
		// A step that declares outcomes must report one of them: a reported outcome outside the list is a clear error,
		// never silently routed (ADR-0117 §3).
		if len(step.Outcomes) > 0 && !contains(step.Outcomes, outcome) {
			return r.fail(ctx, item, fmt.Errorf("step %q reported outcome %q, not one of its declared outcomes %v", step.Name, outcome, step.Outcomes))
		}
		lastOutcome = outcome
		if len(questions) > 0 {
			blocked, err := r.ensureStepClarification(ctx, item, stage, step, questions)
			if err != nil {
				return ctrl.Result{}, err
			}
			if blocked {
				item.Status.Phase = phaseBlocked
				item.Status.Message = "waiting for answers"
				setWaiting(item, "clarification", stage.Name, step.Name, "")
				return r.updateStatus(ctx, item)
			}
		}
	}
	// A decision sheet with unresolved required decisions suspends the stage for a human's answers before its gate,
	// and re-runs it once answered (ADR-0139 §1).
	if res, done, err := r.reconcileDecisions(ctx, item, stage); done || err != nil {
		return res, err
	}
	// Every step succeeded: apply the stage's gate — a human-approval gate suspends here, a check gate runs here, and any
	// other gate (or a loop) routes on the last step's outcome.
	return r.applyGate(ctx, item, compiled, stage, lastOutcome)
}

// latestLiveStepRun is the newest non-superseded run of a stage's step, or nil.
func (r *WorkItemReconciler) latestLiveStepRun(ctx context.Context, item *factoryv1.WorkItem, stage, step string) (*factoryv1.AgentRun, error) {
	var runs factoryv1.AgentRunList
	if err := r.List(ctx, &runs, client.InNamespace(item.Namespace)); err != nil {
		return nil, err
	}
	var newest *factoryv1.AgentRun
	for i := range runs.Items {
		run := &runs.Items[i]
		if run.Spec.WorkItemRef.Name != item.Name || run.Spec.Stage != stage || run.Spec.Step != step || factoryv1.IsSuperseded(run.Labels) {
			continue
		}
		if newest == nil || run.CreationTimestamp.After(newest.CreationTimestamp.Time) ||
			(run.CreationTimestamp.Equal(&newest.CreationTimestamp) && runRoundNumber(run) > runRoundNumber(newest)) {
			newest = run
		}
	}
	return newest, nil
}

// runRoundNumber is a run's round from its label (0 when absent), a tie-breaker for runs created in the same second.
func runRoundNumber(run *factoryv1.AgentRun) int {
	n, _ := strconv.Atoi(run.Labels[factoryv1.RunRoundLabel])
	return n
}

// newStepRun builds a step's AgentRun: the step's own agent, skills, tier, inputs and outputs, falling back to the
// stage's inputs/outputs for a step that declares none (ADR-0117 §3). The compiler requires every step to name its
// agent, so the agent is never inherited from the stage.
func newStepRun(item *factoryv1.WorkItem, stage workflow.Stage, step workflow.Step, ready []factoryv1.Workspace) factoryv1.AgentRun {
	inputs := stepInputs(stage, step)
	outputs := step.Outputs
	if len(outputs) == 0 {
		outputs = stage.Outputs
	}
	return factoryv1.AgentRun{
		ObjectMeta: metav1.ObjectMeta{
			Name:            stepRunName(item, stage.Name, step.Name),
			Namespace:       item.Namespace,
			Labels:          runLabels(item),
			OwnerReferences: []metav1.OwnerReference{ownerRef(item)},
		},
		Spec: factoryv1.AgentRunSpec{
			WorkItemRef: factoryv1.LocalRef{Name: item.Name, Namespace: item.Namespace},
			AgentRef:    deref(step.AgentRef),
			SkillRefs:   step.SkillRefs,
			Stage:       stage.Name,
			Step:        step.Name,
			ModelTier:   step.ModelTier,
			Inputs:      inputs,
			Task:        stepTask(stage.Name, step.Name, outputs, step.Outcomes),
			Outputs:     outputs,
			// The step's declared outcomes travel with the run so the data plane requires one of them in `finish`
			// (ADR-0117 §3), and the step's own budget (when declared) overrides the agent's (ADR-0118 §2).
			Outcomes:   step.Outcomes,
			InputsFrom: step.InputsFrom,
			Seeds:      seedsFor(ready),
			MaxSteps:   step.MaxSteps,
			TTLSeconds: 900,
		},
	}
}

// ensureStepClarification records a step's questions and reports whether the item must still wait for answers. The
// clarification's name is deterministic per (item, stage, step, round), so re-reconciling creates no duplicate (rule 6).
func (r *WorkItemReconciler) ensureStepClarification(ctx context.Context, item *factoryv1.WorkItem, stage workflow.Stage, step workflow.Step, questions []string) (bool, error) {
	answered, err := r.ensureClarification(ctx, item, stepClarificationName(item, stage.Name, step.Name), stage.Name, questions)
	if err != nil {
		return false, err
	}
	return !answered, nil
}

// stepRunName is the deterministic name of a step's AgentRun at the item's current round.
func stepRunName(item *factoryv1.WorkItem, stage, step string) string {
	return fmt.Sprintf("%s-%s-%s-r%d", item.Name, stage, dnsName(step), item.Status.Round)
}

// stepClarificationName is the deterministic name of the Clarification a step's questions create.
func stepClarificationName(item *factoryv1.WorkItem, stage, step string) string {
	return fmt.Sprintf("%s-%s-%s-ask-r%d", item.Name, stage, dnsName(step), item.Status.Round)
}

// stepTask is a step's run task: a short, real instruction naming the stage and step, the outputs it must produce and
// the outcomes it may report (so the agent is told them, ADR-0117 §3), never the runner's placeholder.
func stepTask(stage, step string, outputs, outcomes []string) string {
	task := fmt.Sprintf("Complete step %q of the %q stage of this work item", step, stage)
	if len(outputs) > 0 {
		task += fmt.Sprintf(" and produce its declared outputs: %s", strings.Join(outputs, ", "))
	}
	if len(outcomes) > 0 {
		task += fmt.Sprintf("; report one of these outcomes: %s", strings.Join(outcomes, ", "))
	}
	return task + "."
}

// effectivePolicyRefs is the gate's approval policies narrowed by each repository's approvalPolicyRefs (ADR-0180 §1):
// the intersection, so a repository never widens them. A repository that cannot be resolved narrows to none (fail
// closed: a human decides).
func (r *WorkItemReconciler) effectivePolicyRefs(ctx context.Context, item *factoryv1.WorkItem, refs []string) []string {
	if len(refs) == 0 {
		return nil
	}
	out := slices.Clone(refs)
	for _, ref := range item.Spec.RepositoryRefs {
		if r.Repositories == nil {
			return nil
		}
		repo, err := r.Repositories.Resolve(ctx, ref.Name)
		if err != nil {
			return nil
		}
		if repo.NarrowsApprovalPolicies {
			out = slices.DeleteFunc(out, func(n string) bool { return !slices.Contains(repo.ApprovalPolicyRefs, n) })
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func (r *WorkItemReconciler) reconcileApproval(ctx context.Context, item *factoryv1.WorkItem, compiled *workflow.Compiled, stage workflow.Stage) (ctrl.Result, error) {
	name := childName(item, stage.Name)
	var approval factoryv1.Approval
	err := r.Get(ctx, types.NamespacedName{Namespace: item.Namespace, Name: name}, &approval)
	if apierrors.IsNotFound(err) {
		approval = factoryv1.Approval{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: item.Namespace, OwnerReferences: []metav1.OwnerReference{ownerRef(item)}},
			Spec: factoryv1.ApprovalSpec{
				WorkItemRef: factoryv1.LocalRef{Name: item.Name, Namespace: item.Namespace},
				Stage:       stage.Name,
				Approvers:   approverNames(stage.Gate.Approvers),
				Criteria:    stage.Gate.Criteria,
				GateType:    stage.Gate.Type,
				Workflow:    workflowName(item),
				Commit:      item.Status.CandidateCommit,
				PolicyRefs:  r.effectivePolicyRefs(ctx, item, stage.Gate.PolicyRefs),
			},
		}
		for _, ref := range item.Spec.RepositoryRefs {
			approval.Spec.Repositories = append(approval.Spec.Repositories, ref.Name)
		}
		if err := r.Create(ctx, &approval); err != nil && !apierrors.IsAlreadyExists(err) {
			return ctrl.Result{}, err
		}
		item.Status.Phase = phaseAwaitingApproval
		item.Status.Message = "waiting for a human decision"
		setWaiting(item, "approval", stage.Name, "", "")
		return r.updateStatus(ctx, item)
	}
	if err != nil {
		return ctrl.Result{}, err
	}

	switch approval.Spec.Decision {
	case "approve":
		// The publish effects run only after the human approves (ADR-0117 §5, ADR-0129 §1): a rejected stage publishes
		// nothing. Each effect's outbox key is deterministic, so re-reconciling enqueues nothing new.
		if stage.Publish != nil && len(stage.Publish.Effects) > 0 {
			if err := r.ensurePublish(ctx, item, stage); err != nil {
				return r.fail(ctx, item, err)
			}
		}
		return r.advance(ctx, item, compiled, stage.Name, "approve")
	case "reject":
		next, end := compiled.RejectRoute(stage.Name)
		if end || next == "" {
			item.Status.Phase = phaseClosed
			item.Status.Message = "rejected"
			return r.updateStatus(ctx, item)
		}
		return r.enterStage(ctx, item, next, "reject")
	default:
		item.Status.Phase = phaseAwaitingApproval
		item.Status.Message = "waiting for a human decision"
		setWaiting(item, "approval", stage.Name, "", "")
		return r.updateStatus(ctx, item)
	}
}

// reconcileClarification records a stage run's questions as a durable Clarification and either resumes the item (the
// questions are answered) or blocks it (the questions reach the source first, rule 7).
func (r *WorkItemReconciler) reconcileClarification(ctx context.Context, item *factoryv1.WorkItem, compiled *workflow.Compiled, stage workflow.Stage, questions []string) (ctrl.Result, error) {
	answered, err := r.ensureClarification(ctx, item, childName(item, stage.Name), stage.Name, questions)
	if err != nil {
		return ctrl.Result{}, err
	}
	if answered {
		// Answered: resume the item (the answers are recorded on the clarification).
		return r.advance(ctx, item, compiled, stage.Name, item.Status.LastOutcome)
	}
	item.Status.Phase = phaseBlocked
	item.Status.Message = "waiting for answers"
	setWaiting(item, "clarification", stage.Name, "", "")
	return r.updateStatus(ctx, item)
}

// ensureClarification records a run's questions as a durable Clarification with the given deterministic name and reports
// whether every question has been answered. While the questions are open it publishes them to the source first (rule 7:
// the engine enqueues, the outbox delivers; ADR-0104 §5) — the publish key is idempotent per clarification, so
// re-reconciling enqueues nothing new, and an answered clarification is never re-published. The name is deterministic,
// so re-reconciling creates no duplicate (rule 6). It is shared by the stage-level and step-level clarification paths.
func (r *WorkItemReconciler) ensureClarification(ctx context.Context, item *factoryv1.WorkItem, name, stage string, questions []string) (answered bool, err error) {
	var clarification factoryv1.Clarification
	getErr := r.Get(ctx, types.NamespacedName{Namespace: item.Namespace, Name: name}, &clarification)
	if apierrors.IsNotFound(getErr) {
		clarification = factoryv1.Clarification{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: item.Namespace, OwnerReferences: []metav1.OwnerReference{ownerRef(item)}},
			Spec: factoryv1.ClarificationSpec{
				WorkItemRef: factoryv1.LocalRef{Name: item.Name, Namespace: item.Namespace},
				Stage:       stage,
				Questions:   questions,
			},
		}
		if err := r.Create(ctx, &clarification); err != nil && !apierrors.IsAlreadyExists(err) {
			return false, err
		}
	} else if getErr != nil {
		return false, getErr
	}
	if len(clarification.Spec.Answers) >= len(clarification.Spec.Questions) {
		return true, nil
	}
	if err := r.publishQuestions(ctx, item, &clarification); err != nil {
		return false, err
	}
	return false, nil
}

// publishQuestions enqueues a `comment` OutboxMessage carrying a clarification's questions, when the item was synced
// from a bidirectional source. A nil Outbox or Sources, an item with no external reference, or a one-way source makes
// it a no-op, so M2 items (created by hand) are unaffected.
func (r *WorkItemReconciler) publishQuestions(ctx context.Context, item *factoryv1.WorkItem, clarification *factoryv1.Clarification) error {
	if r.Outbox == nil || r.Sources == nil || item.Spec.ExternalRef == nil {
		return nil
	}
	src, err := r.Sources.Resolve(ctx, item.Spec.SourceRef.Name)
	if err != nil {
		// The source is unknown: the clarification still blocks the item; only the write-back is skipped.
		logf.FromContext(ctx).Error(err, "could not resolve the item's source; not publishing the questions",
			"workitem", item.Name, "source", item.Spec.SourceRef.Name)
		return nil
	}
	if !src.Sync.Bidirectional {
		return nil
	}
	payload, err := json.Marshal(map[string]string{"body": formatQuestions(clarification.Spec.Stage, clarification.Spec.Questions)})
	if err != nil {
		return err
	}
	owner := ownerRef(item)
	return r.Outbox.Enqueue(ctx, outbox.Message{
		Key:        clarification.Name + "-questions",
		Namespace:  item.Namespace,
		Source:     src.Name,
		ExternalID: item.Spec.ExternalRef.ID,
		Action:     "comment",
		Payload:    payload,
		Owner:      &owner,
	})
}

// formatQuestions renders a clarification's questions as a comment body.
func formatQuestions(stage string, questions []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "**Software Factory needs more information** (stage `%s`):\n\n", stage)
	for i, q := range questions {
		fmt.Fprintf(&b, "%d. %s\n", i+1, q)
	}
	b.WriteString("\n_Reply to this issue to answer; the work item resumes automatically._\n")
	return b.String()
}

// reconcileCheckStage runs the gate's named check against the item's candidate commit and routes on the evidence
// (ADR-0103 §3). The CheckRun has a deterministic name, so re-reconciling creates no duplicate.
func (r *WorkItemReconciler) reconcileCheckStage(ctx context.Context, item *factoryv1.WorkItem, compiled *workflow.Compiled, stage workflow.Stage) (ctrl.Result, error) {
	name := childName(item, stage.Name)
	var cr factoryv1.CheckRun
	err := r.Get(ctx, types.NamespacedName{Namespace: item.Namespace, Name: name}, &cr)
	if apierrors.IsNotFound(err) {
		if len(item.Spec.RepositoryRefs) == 0 {
			return r.fail(ctx, item, fmt.Errorf("check gate %q has no repository to run the check against", stage.Name))
		}
		if item.Status.CandidateCommit == "" {
			// The stage's runs changed no code: a human decides (restart the stage, or end the item) — Blocked, not
			// Failed (ADR-0178's direction, ADR-0196 §7).
			item.Status.Phase = phaseBlocked
			item.Status.Message = fmt.Sprintf("check gate %q has no candidate commit to verify: the stage's runs changed no code. Restart the stage, or end the item if there was nothing to change", stage.Name)
			return r.updateStatus(ctx, item)
		}
		cr = factoryv1.CheckRun{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: item.Namespace, Labels: map[string]string{factoryv1.CheckRunStageLabel: stage.Name}, OwnerReferences: []metav1.OwnerReference{ownerRef(item)}},
			Spec: factoryv1.CheckRunSpec{
				WorkItemRef:   factoryv1.LocalRef{Name: item.Name, Namespace: item.Namespace},
				RepositoryRef: factoryv1.LocalRef{Name: item.Spec.RepositoryRefs[0].Name, Namespace: item.Namespace},
				Check:         stage.Gate.Check,
				Commit:        item.Status.CandidateCommit,
			},
		}
		if err := r.Create(ctx, &cr); err != nil && !apierrors.IsAlreadyExists(err) {
			return ctrl.Result{}, err
		}
		item.Status.Phase = phaseRunning
		item.Status.Message = "waiting for the check"
		setWaiting(item, "check", stage.Name, "", "")
		return r.updateStatus(ctx, item)
	}
	if err != nil {
		return ctrl.Result{}, err
	}

	switch cr.Status.Phase {
	case factoryv1.CheckRunSucceeded:
		return r.routeCheck(ctx, item, compiled, stage, &cr, "pass")
	case factoryv1.CheckRunFailed:
		return r.routeCheck(ctx, item, compiled, stage, &cr, "fail")
	default:
		item.Status.Phase = phaseRunning
		item.Status.Message = "waiting for the check"
		setWaiting(item, "check", stage.Name, "", "")
		return r.updateStatus(ctx, item)
	}
}

// routeCheck records the check evidence on the item and routes it: pass follows routes[pass] (else the next declared
// stage), fail follows routes[fail] (else the item fails — a failed check never silently ends the item as Done).
func (r *WorkItemReconciler) routeCheck(ctx context.Context, item *factoryv1.WorkItem, compiled *workflow.Compiled, stage workflow.Stage, cr *factoryv1.CheckRun, outcome string) (ctrl.Result, error) {
	result := cr.Status.Result
	if result == "" {
		if outcome == "pass" {
			result = factoryv1.CheckPass
		} else {
			result = factoryv1.CheckFail
		}
	}
	item.Status.LastCheck = &factoryv1.CheckSummary{Name: cr.Spec.Check, Result: result, EvidenceRef: cr.Name}

	// A check that could not run (its toolchain was not provisioned, the sandbox failed) says nothing about the work:
	// re-doing the stage cannot fix it, so the item blocks for a human instead of following the fail route (ADR-0156,
	// ADR-0196 §8).
	if outcome == "fail" && cr.Status.FailureClass == factoryv1.FailureClassInfrastructure {
		item.Status.Phase = phaseBlocked
		item.Status.Message = fmt.Sprintf("check %s could not run (infrastructure): %s. Fix the environment, then restart the stage %s",
			cr.Spec.Check, cr.Status.Message, stage.Name)
		return r.updateStatus(ctx, item)
	}

	next, end, declared := compiled.DeclaredRoute(stage.Name, outcome)
	if declared {
		if end || next == "" {
			// A failed check never reads as a successful completion, even when the gate declares an ending fail route.
			if outcome == "fail" {
				return r.fail(ctx, item, fmt.Errorf("check %s failed", stage.Gate.Check))
			}
			return r.finish(ctx, item, "workflow finished")
		}
		return r.enterStage(ctx, item, next, outcome)
	}

	if outcome == "pass" {
		// Like an automated stage: advance to the next declared stage, else finish.
		if next, ok := compiled.Next(stage.Name); ok {
			return r.enterStage(ctx, item, next, outcome)
		}
		return r.finish(ctx, item, "workflow finished")
	}

	// A failed check with no route fails the item; a failed check never silently ends the item as Done.
	message := "check failed"
	if cr.Status.Message != "" {
		message = "check failed: " + cr.Status.Message
	}
	return r.fail(ctx, item, errors.New(message))
}

func (r *WorkItemReconciler) advance(ctx context.Context, item *factoryv1.WorkItem, compiled *workflow.Compiled, stage, outcome string) (ctrl.Result, error) {
	// A stage loop takes precedence over the gate: when the step's outcome matches, the item returns to the loop's
	// stage, bounded by maxAttempts (ADR-0117 §4).
	if st, ok := compiled.Get(stage); ok && loop.Fires(st.Loop, "outcome", outcome) {
		return r.loop(ctx, item, compiled, stage, st.Loop, "the step reported "+outcome)
	}
	next, end := compiled.Route(stage, outcome)
	if end || next == "" {
		return r.finish(ctx, item, "workflow finished")
	}
	return r.enterStage(ctx, item, next, outcome)
}

// loop redoes a block when its signal fired (ADR-0117 §4, ADR-0156): the loop's goto stage, or — without goto — the
// stage itself, bounded by maxAttempts. The attempts are derived from the item's runs (rule 6, loopAttempts);
// exhaustion blocks the item for a human (Restart or Feedback resume it), never silently.
func (r *WorkItemReconciler) loop(ctx context.Context, item *factoryv1.WorkItem, compiled *workflow.Compiled, stage string, lp *factoryv1.StageLoopSpec, last string) (ctrl.Result, error) {
	target := lp.Goto
	if target == "" {
		target = stage
	}
	if _, ok := compiled.Get(target); !ok {
		return r.fail(ctx, item, fmt.Errorf("stage %q loops to unknown stage %q", stage, target))
	}
	used, err := r.loopAttempts(ctx, item, stage, "")
	if err != nil {
		return ctrl.Result{}, err
	}
	if used >= int(lp.MaxAttempts) {
		return r.blockExhausted(ctx, item, "stage "+stage, lp, last)
	}
	_, value, _ := loop.Of(lp.When)
	return r.enterStage(ctx, item, target, value)
}

// loopAttempts is the one attempt counter of a loop's block (ADR-0156): how many redos the block has had. A stage's
// redos are its visits after the first; a Unit's are its attempt runs in the current round after the first. Superseded
// runs never count, so a restart resets the counter.
func (r *WorkItemReconciler) loopAttempts(ctx context.Context, item *factoryv1.WorkItem, stage, unit string) (int, error) {
	if unit == "" {
		visits, err := r.stageVisits(ctx, item, stage)
		return max(visits-1, 0), err
	}
	var runs factoryv1.AgentRunList
	if err := r.List(ctx, &runs, client.InNamespace(item.Namespace)); err != nil {
		return 0, err
	}
	round := strconv.Itoa(int(item.Status.Round))
	attempts := map[int]bool{}
	for i := range runs.Items {
		run := &runs.Items[i]
		if run.Spec.WorkItemRef.Name == item.Name && run.Spec.Stage == stage && run.Spec.Unit == unit &&
			!factoryv1.IsSuperseded(run.Labels) && run.Labels[factoryv1.RunRoundLabel] == round {
			attempts[runAttempt(run)] = true
		}
	}
	return max(len(attempts)-1, 0), nil
}

// blockExhausted blocks the item when a loop has no attempts left: a human decides (Restart or Feedback resume it).
func (r *WorkItemReconciler) blockExhausted(ctx context.Context, item *factoryv1.WorkItem, block string, lp *factoryv1.StageLoopSpec, last string) (ctrl.Result, error) {
	reason := fmt.Sprintf("%s: the loop on %s used all %d attempt(s); last: %s", block, loop.Describe(lp), lp.MaxAttempts, last)
	return r.blockHuman(ctx, item, reason, "restart or give feedback to continue")
}

// stageVisits counts how many times the item has entered a stage, derived from the item's runs (rule 6). Every run the
// engine creates carries the durable round label (RunRoundLabel), so the distinct labels are the visits — a property of
// the resource, independent of the run's name. A run without the label (a hand-made run) falls back to its name's round
// suffix.
func (r *WorkItemReconciler) stageVisits(ctx context.Context, item *factoryv1.WorkItem, stage string) (int, error) {
	var runs factoryv1.AgentRunList
	if err := r.List(ctx, &runs, client.InNamespace(item.Namespace)); err != nil {
		return 0, err
	}
	rounds := map[string]bool{}
	for _, run := range runs.Items {
		// A run a restart superseded is history: the loop bound counts only the current attempt's visits (ADR-0133).
		if run.Spec.WorkItemRef.Name != item.Name || run.Spec.Stage != stage || factoryv1.IsSuperseded(run.Labels) {
			continue
		}
		round := run.Labels[factoryv1.RunRoundLabel]
		if round == "" {
			round = runRound(run.Name)
		}
		// After a step restart (ADR-0138) the kept earlier-step runs belong to the restarted visit, not to a visit of
		// their own: only the current round counts for this stage.
		if item.Status.StartStep != "" && stage == item.Status.Stage && round != strconv.Itoa(int(item.Status.Round)) {
			continue
		}
		rounds[round] = true
	}
	return len(rounds), nil
}

// runRound extracts the stage-visit round from a run's deterministic name (`<item>-<stage>[-<step>]-r<round>`). It is a
// fallback only for a run that predates the round label; every run the engine creates carries the label.
func runRound(name string) string {
	if i := strings.LastIndex(name, "-r"); i >= 0 {
		return name[i+2:]
	}
	return name
}

// runLabels are the labels every AgentRun the engine creates carries: the item's stage-visit round, so the loop bound
// is derived from the runs (rule 6) rather than from their names.
func runLabels(item *factoryv1.WorkItem) map[string]string {
	return map[string]string{factoryv1.RunRoundLabel: strconv.Itoa(int(item.Status.Round))}
}

// MaxStageVisits bounds how often a stage is entered between restarts, whatever routes there (ADR-0196 §8).
const MaxStageVisits = 10

func (r *WorkItemReconciler) enterStage(ctx context.Context, item *factoryv1.WorkItem, stage, lastOutcome string) (ctrl.Result, error) {
	// Defence in depth (ADR-0196 §8): no route may re-enter a stage without bound. A restart supersedes the earlier
	// visits, so a human resets the count.
	if visits, err := r.stageVisits(ctx, item, stage); err != nil {
		return ctrl.Result{}, err
	} else if visits >= MaxStageVisits {
		item.Status.Phase = phaseBlocked
		item.Status.Message = fmt.Sprintf("stage %s was entered %d times without converging (last outcome %q); find the cause, then restart the stage",
			stage, visits, lastOutcome)
		return r.updateStatus(ctx, item)
	}
	item.Status.Stage = stage
	item.Status.Round++
	item.Status.Phase = phaseRunning
	item.Status.LastOutcome = lastOutcome
	item.Status.Message = ""
	item.Status.StartStep = ""
	item.Status.UnitRetry = nil
	item.Status.UnitRedo = nil
	clearWaiting(item)
	if item.Status.Recovery != nil {
		item.Status.Recovery.Stall = nil
	}
	return r.updateStatus(ctx, item)
}

func (r *WorkItemReconciler) fail(ctx context.Context, item *factoryv1.WorkItem, err error) (ctrl.Result, error) {
	item.Status.Phase = phaseFailed
	item.Status.Message = err.Error()
	clearWaiting(item)
	return r.updateStatus(ctx, item)
}

// syncOwnerHistory appends an audited ownership change to status when spec.owner differs from the recorded history
// (ADR-0220 §2). The actor and action come from the annotations the ownership command wrote; the controller never
// guesses an owner itself.
func (r *WorkItemReconciler) syncOwnerHistory(ctx context.Context, item *factoryv1.WorkItem) (bool, error) {
	// Pending audit entries written by the ownership command are the authoritative sequence of changes.
	if raw := item.Annotations[ownership.AuditAnnotation]; raw != "" {
		var pending []factoryv1.OwnershipChange
		if err := json.Unmarshal([]byte(raw), &pending); err != nil {
			logf.FromContext(ctx).Error(err, "Ignoring a malformed ownership audit annotation", "workitem", item.Name)
		}
		changed := false
		for _, p := range pending {
			if ownerChangeRecorded(item.Status.OwnerHistory, p) {
				continue
			}
			item.Status.OwnerHistory = append(item.Status.OwnerHistory, p)
			changed = true
		}
		if changed {
			item.Status.ObservedGeneration = item.Generation
			if err := r.Status().Update(ctx, item); err != nil {
				return false, err
			}
		}
		base := item.DeepCopy()
		delete(item.Annotations, ownership.AuditAnnotation)
		if err := r.Patch(ctx, item, client.MergeFrom(base)); err != nil {
			return false, err
		}
		if changed {
			return true, nil
		}
	}
	var last *factoryv1.PrincipalSnapshot
	if n := len(item.Status.OwnerHistory); n > 0 {
		prev := item.Status.OwnerHistory[n-1].To
		last = &prev
	}
	same := func(a, b *factoryv1.PrincipalSnapshot) bool {
		if a == nil || b == nil {
			return a == nil && b == nil
		}
		return a.Issuer == b.Issuer && a.Subject == b.Subject && a.Email == b.Email && a.DisplayName == b.DisplayName
	}
	if same(last, item.Spec.Owner) {
		return false, nil
	}
	if item.Spec.Owner == nil {
		// An owner is never silently removed; ignore a manual clear (history is preserved).
		return false, nil
	}
	action := item.Annotations[ownership.ActionAnnotation]
	if action == "" {
		action = "assign"
	}
	actor := item.Annotations[ownership.ChangedByAnnotation]
	if actor == "" {
		actor = "unknown (unattributed)"
	}
	item.Status.OwnerHistory = append(item.Status.OwnerHistory, factoryv1.OwnershipChange{
		Action: action, From: last, To: *item.Spec.Owner, Actor: actor, At: metav1.Now(),
	})
	if err := r.Status().Update(ctx, item); err != nil {
		return false, err
	}
	return true, nil
}

// ownerChangeRecorded reports whether an audited change is already in the history (dedupe for a retried clear).
func ownerChangeRecorded(history []factoryv1.OwnershipChange, c factoryv1.OwnershipChange) bool {
	for _, h := range history {
		if h.Action == c.Action && h.Actor == c.Actor && h.To.Issuer == c.To.Issuer && h.To.Subject == c.To.Subject && h.At.Equal(&c.At) {
			return true
		}
	}
	return false
}

func (r *WorkItemReconciler) updateStatus(ctx context.Context, item *factoryv1.WorkItem) (ctrl.Result, error) {
	item.Status.ObservedGeneration = item.Generation
	// lastActivityAt (ADR-0212): the cached copy is the status this reconcile read at its start (item is a mutated copy
	// of it), so the comparison sees the whole reconcile's change. Invariant: any other status write in the same
	// reconcile must not touch phase/stage/round/message, or that change would go unstamped. A not-found read (the
	// item is gone from the cache) stamps; any other read error leaves the value as it is.
	var prev factoryv1.WorkItem
	err := r.Get(ctx, client.ObjectKeyFromObject(item), &prev)
	if (err != nil && apierrors.IsNotFound(err)) || (err == nil && activityChanged(&prev.Status, &item.Status)) {
		now := metav1.Now()
		item.Status.LastActivityAt = &now
	}
	condition := metav1.ConditionUnknown
	switch item.Status.Phase {
	case phaseDone:
		condition = metav1.ConditionTrue
	case phaseFailed, phaseClosed:
		condition = metav1.ConditionFalse
	}
	meta.SetStatusCondition(&item.Status.Conditions, metav1.Condition{
		Type:               "Ready",
		Status:             condition,
		Reason:             string(item.Status.Phase),
		Message:            item.Status.Message,
		ObservedGeneration: item.Generation,
	})
	if err := r.Status().Update(ctx, item); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{}, nil
}

// activityChanged reports a meaningful status change (ADR-0212): phase, stage, round or message. Bookkeeping fields
// (restartHandled, feedback, seen marks, observedGeneration) never count.
func activityChanged(prev, next *factoryv1.WorkItemStatus) bool {
	return prev.Phase != next.Phase || prev.Stage != next.Stage || prev.Round != next.Round || prev.Message != next.Message
}

const (
	phaseRunning          factoryv1.WorkItemPhase = "Running"
	phaseBlocked          factoryv1.WorkItemPhase = "Blocked"
	phaseAwaitingApproval factoryv1.WorkItemPhase = "AwaitingApproval"
	phaseDone             factoryv1.WorkItemPhase = "Done"
	phaseClosed           factoryv1.WorkItemPhase = "Closed"
	phaseFailed           factoryv1.WorkItemPhase = "Failed"
)

func ownerRef(item *factoryv1.WorkItem) metav1.OwnerReference {
	controller := true
	return metav1.OwnerReference{
		APIVersion: factoryv1.GroupVersion.String(),
		Kind:       "WorkItem",
		Name:       item.Name,
		UID:        item.UID,
		Controller: &controller,
	}
}

// signalStage is the stage the signal artifact is recorded under. The signal is the item's entry artifact — authored by
// the item, read by the workflow's first stage — so it belongs to no workflow stage; this stable, workflow-independent
// name keeps the artifact's stage meaningful even if the workflow changes (ADR-0121 §1).
const signalStage = "signal"

// signalType is the ArtifactType name of the item's intent (artifacts/artifact-types.yaml).
const signalType = "signal"

// signalGenerationAnnotation records the item metadata.generation a signal version was rendered from (ADR-0175 §1).
const signalGenerationAnnotation = "factory.ai-dlc.io/item-generation"

// signalArtifactName is the deterministic name of the item's first signal version.
func signalArtifactName(item *factoryv1.WorkItem) string { return item.Name + "-signal" }

// signalVersionName is the content-addressed name of a later signal version (ADR-0175 §1), so a repeated reconcile never
// creates a duplicate and a change back to an earlier text finds that version.
func signalVersionName(item *factoryv1.WorkItem, content string) string {
	sum := sha256.Sum256([]byte(content))
	return item.Name + "-signal-" + hex.EncodeToString(sum[:])[:10]
}

// ensureSignalArtifact keeps the item's live signal equal to its rendered intent (ADR-0121 §1, ADR-0175): the signal is
// immutable, so a changed intent gets a new version rather than a rewrite. Exactly one version is live; the others carry
// the superseded label (the rule every input already resolves by), stay as history and are never delivered. A change
// back to an earlier intent makes that version live again (labels are metadata; content is never touched), so "newest"
// is simply "live" and never inferred from a timestamp. The versions are owned by the item and produced by the WorkItem
// controller for every item, a manual item and a synced one alike. Nothing restarts: the next run reads the live one.
func (r *WorkItemReconciler) ensureSignalArtifact(ctx context.Context, item *factoryv1.WorkItem) error {
	want := signalContent(item)
	var list factoryv1.ArtifactList
	if err := r.List(ctx, &list, client.InNamespace(item.Namespace)); err != nil {
		return err
	}
	var versions []*factoryv1.Artifact
	var target *factoryv1.Artifact
	for i := range list.Items {
		a := &list.Items[i]
		if a.Spec.WorkItemRef.Name != item.Name || a.Spec.ArtifactTypeRef.Name != signalType || a.Spec.Stage != signalStage {
			continue
		}
		versions = append(versions, a)
		// A live match wins over a superseded one; a restart-superseded version is never revived (it is not ours).
		if a.Spec.Content == want && a.Labels[factoryv1.RestartSupersededLabel] == "" &&
			(target == nil || factoryv1.IsSuperseded(target.Labels)) {
			target = a
		}
	}
	if target == nil {
		name := signalArtifactName(item)
		for _, v := range versions {
			if v.Name == name {
				name = signalVersionName(item, want)
				break
			}
		}
		target = &factoryv1.Artifact{
			ObjectMeta: metav1.ObjectMeta{
				Name:            name,
				Namespace:       item.Namespace,
				Annotations:     map[string]string{signalGenerationAnnotation: strconv.FormatInt(item.Generation, 10)},
				OwnerReferences: []metav1.OwnerReference{ownerRef(item)},
			},
			Spec: factoryv1.ArtifactSpec{
				WorkItemRef:     factoryv1.LocalRef{Name: item.Name, Namespace: item.Namespace},
				Stage:           signalStage,
				ArtifactTypeRef: factoryv1.LocalRef{Name: signalType, Namespace: item.Namespace},
				Content:         want,
			},
		}
		if err := r.Create(ctx, target); apierrors.IsAlreadyExists(err) {
			// The name is taken by a version this reconcile did not see as a live match: a restart-superseded one (it is
			// not ours to revive) or one the cache has not shown yet. Confirm it before superseding anything.
			var existing factoryv1.Artifact
			if err := r.Get(ctx, types.NamespacedName{Namespace: item.Namespace, Name: name}, &existing); err != nil {
				return err
			}
			if existing.Spec.Content != want || existing.Labels[factoryv1.RestartSupersededLabel] != "" {
				// Safe option: create nothing and leave the other versions as they are, so the current live version
				// stays the one live signal (never zero) rather than reviving what a restart deliberately retired.
				logf.FromContext(ctx).Info("Signal version name is taken by a retired version; keeping the live one", "artifact", name)
				return nil
			}
			target = &existing
			if err := r.reviveSignal(ctx, item, target); err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
	} else if err := r.reviveSignal(ctx, item, target); err != nil {
		return err
	}
	// Supersede every other live version only after the target is live, so a reader never sees no signal.
	for _, v := range versions {
		if v.Name == target.Name || factoryv1.IsSuperseded(v.Labels) {
			continue
		}
		if v.Labels == nil {
			v.Labels = map[string]string{}
		}
		v.Labels[factoryv1.ArtifactSupersededLabel] = "true"
		if err := r.Update(ctx, v); err != nil {
			return err
		}
	}
	return nil
}

// reviveSignal makes a version carrying the superseded label live again after a change back, recorded at the current
// generation. Only ArtifactSupersededLabel is removed — never RestartSupersededLabel — and content is never touched.
func (r *WorkItemReconciler) reviveSignal(ctx context.Context, item *factoryv1.WorkItem, a *factoryv1.Artifact) error {
	if a.Labels[factoryv1.ArtifactSupersededLabel] == "" {
		return nil
	}
	delete(a.Labels, factoryv1.ArtifactSupersededLabel)
	if a.Annotations == nil {
		a.Annotations = map[string]string{}
	}
	a.Annotations[signalGenerationAnnotation] = strconv.FormatInt(item.Generation, 10)
	return r.Update(ctx, a)
}

// signalContent renders the item's intent as the signal artifact's Markdown body (ADR-0121 §1): the title, the
// description, the team context and the source, so the workflow's first stage reads the raw request as a file rather
// than a prompt (ADR-0118 §4).
func signalContent(item *factoryv1.WorkItem) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n", item.Spec.Title)
	if item.Spec.Description != "" {
		fmt.Fprintf(&b, "\n%s\n", item.Spec.Description)
	}
	if item.Spec.Context != "" {
		fmt.Fprintf(&b, "\n## Context\n\n%s\n", item.Spec.Context)
	}
	b.WriteString("\n## Source\n\n")
	fmt.Fprintf(&b, "- source: %s\n", item.Spec.SourceRef.Name)
	if item.Spec.ExternalRef != nil {
		switch {
		case item.Spec.ExternalRef.URL != "":
			fmt.Fprintf(&b, "- external: %s\n", item.Spec.ExternalRef.URL)
		case item.Spec.ExternalRef.ID != "":
			fmt.Fprintf(&b, "- external: %s\n", item.Spec.ExternalRef.ID)
		}
	}
	return b.String()
}

// childName is the deterministic name of the durable child a stage creates.
func childName(item *factoryv1.WorkItem, stage string) string {
	return fmt.Sprintf("%s-%s-r%d", item.Name, stage, item.Status.Round)
}

// stageTask is the run's task: a short, real instruction naming the stage, never the runner's placeholder ("do the
// task"). When the run has inputs, the controller appends their index (ADR-0118 §8).
func stageTask(stage string, outputs []string) string {
	if len(outputs) == 0 {
		return fmt.Sprintf("Complete the %q stage of this work item.", stage)
	}
	return fmt.Sprintf("Complete the %q stage of this work item and produce its declared outputs: %s.",
		stage, strings.Join(outputs, ", "))
}

func deref(ref *factoryv1.LocalRef) factoryv1.LocalRef {
	if ref == nil {
		return factoryv1.LocalRef{}
	}
	return *ref
}

// approverNames projects a gate's approvers to the role (or name) each names, for the durable Approval resource
// (ADR-0117 §5). A role wins over a bare name; an entry naming neither is skipped.
func approverNames(approvers []factoryv1.ApproverSpec) []string {
	out := make([]string, 0, len(approvers))
	for _, a := range approvers {
		switch {
		case a.Role != "":
			out = append(out, a.Role)
		case a.Name != "":
			out = append(out, a.Name)
		}
	}
	return out
}

// ensureWorkspaces creates one Workspace per repositoryRef (deterministic name, owned by the item) and reports whether
// the item must wait (a workspace is not Ready yet) or fail (a workspace failed). ready holds the item's Ready
// workspaces, used to seed every AgentRun with the same pinned code state (ADR-0102 §3). Items with no repositoryRefs
// skip this entirely, so M2 items keep working.
func (r *WorkItemReconciler) ensureWorkspaces(ctx context.Context, item *factoryv1.WorkItem) (ready []factoryv1.Workspace, wait bool, failMsg string, err error) {
	if len(item.Spec.RepositoryRefs) == 0 {
		return nil, false, "", nil
	}

	// First make sure every repository has its Workspace, so none is skipped because a sibling is not Ready yet.
	workspaces := make([]factoryv1.Workspace, 0, len(item.Spec.RepositoryRefs))
	for _, ref := range item.Spec.RepositoryRefs {
		name := workspaceName(item, ref.Name)
		var ws factoryv1.Workspace
		getErr := r.Get(ctx, types.NamespacedName{Namespace: item.Namespace, Name: name}, &ws)
		if apierrors.IsNotFound(getErr) {
			ws = factoryv1.Workspace{
				ObjectMeta: metav1.ObjectMeta{
					Name:            name,
					Namespace:       item.Namespace,
					OwnerReferences: []metav1.OwnerReference{ownerRef(item)},
				},
				Spec: factoryv1.WorkspaceSpec{
					WorkItemRef:   factoryv1.LocalRef{Name: item.Name, Namespace: item.Namespace},
					RepositoryRef: factoryv1.LocalRef{Name: ref.Name, Namespace: item.Namespace},
					// The item pins the revision its runs start from (ADR-0129 §3): the workspace's base resolves to it,
					// so every run of the item checks out that revision (empty keeps the repository's pinned base).
					BaseRef: item.Spec.Revision,
				},
			}
			if createErr := r.Create(ctx, &ws); createErr != nil && !apierrors.IsAlreadyExists(createErr) {
				return nil, false, "", createErr
			}
		} else if getErr != nil {
			return nil, false, "", getErr
		} else if ws.Status.Phase == factoryv1.WorkspaceReady && ws.Spec.BaseRef != item.Spec.Revision {
			// The item was re-pinned at a new revision (a re-review at the latest revision, ADR-0141 §3): the code
			// state of the old revision is replaced — delete the workspace (its finalizer removes the files) and wait;
			// it is recreated at the new revision, so every new run starts from the new head.
			if delErr := r.Delete(ctx, &ws); delErr != nil && !apierrors.IsNotFound(delErr) {
				return nil, false, "", delErr
			}
			wait = true
			continue
		} else if ws.Status.Phase != factoryv1.WorkspaceReady && ws.Spec.BaseRef != item.Spec.Revision {
			// A revision set after the workspace was created is honoured while the code state is not pinned yet; a
			// Ready workspace is not re-based (its runs already started from the pinned commit).
			ws.Spec.BaseRef = item.Spec.Revision
			if updateErr := r.Update(ctx, &ws); updateErr != nil {
				return nil, false, "", updateErr
			}
		}
		workspaces = append(workspaces, ws)
	}

	// Then decide: a failed workspace fails the item; otherwise every workspace must be Ready before a run starts.
	for _, ws := range workspaces {
		switch ws.Status.Phase {
		case factoryv1.WorkspaceReady:
			ready = append(ready, ws)
		case factoryv1.WorkspaceFailed:
			msg := ws.Status.Message
			if msg == "" {
				msg = "workspace preparation failed"
			}
			return nil, false, fmt.Sprintf("repository %s: %s", ws.Spec.RepositoryRef.Name, msg), nil
		default:
			// Pending or Preparing: the code state is not pinned yet, so no run may start.
			wait = true
		}
	}
	return ready, wait, "", nil
}

// seedsFor turns the item's Ready workspaces into the seed of every AgentRun, so all agents see the same pinned code.
func seedsFor(ready []factoryv1.Workspace) []factoryv1.Seed {
	if len(ready) == 0 {
		return nil
	}
	seeds := make([]factoryv1.Seed, 0, len(ready))
	for _, ws := range ready {
		seeds = append(seeds, factoryv1.Seed{
			Repository: ws.Spec.RepositoryRef.Name,
			Commit:     ws.Status.BaseCommit,
			Path:       ws.Status.Path,
		})
	}
	return seeds
}

// workspaceName is the deterministic name of the Workspace for an item's repository.
func workspaceName(item *factoryv1.WorkItem, repository string) string {
	return fmt.Sprintf("%s-%s", item.Name, repository)
}

// workflowName is the item's workflow reference name ("" when it has none).
func workflowName(item *factoryv1.WorkItem) string {
	if item.Spec.WorkflowRef == nil {
		return ""
	}
	return item.Spec.WorkflowRef.Name
}
