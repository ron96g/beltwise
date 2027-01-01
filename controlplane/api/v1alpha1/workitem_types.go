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

package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// WorkItemPhase is the lifecycle phase of a WorkItem.
// +kubebuilder:validation:Enum=New;Running;Waiting;Blocked;AwaitingApproval;Done;Closed;Failed
type WorkItemPhase string

// Terminal WorkItem phases.
const (
	WorkItemDone   WorkItemPhase = "Done"
	WorkItemClosed WorkItemPhase = "Closed"
	WorkItemFailed WorkItemPhase = "Failed"
)

// ExternalRef is a synced item's reference in its Source (e.g. a GitHub issue). It makes sync idempotent and lets the
// factory write back to the source (ADR-0104 §4/§5).
type ExternalRef struct {
	// ID is the item's id in the source (e.g. a GitHub issue number).
	ID string `json:"id"`
	// URL is the item's address in the source.
	// +optional
	URL string `json:"url,omitempty"`
}

// PrincipalSnapshot is a human's identity as the OIDC provider asserted it (ADR-0220 §2). It is a snapshot, not a
// reference to a User kind: the IdP is the directory and the snapshot survives a user's later departure.
type PrincipalSnapshot struct {
	// Issuer is the OIDC issuer that asserted the identity.
	// +kubebuilder:validation:MinLength=1
	Issuer string `json:"issuer"`
	// Subject is the identity's immutable subject claim in that issuer.
	// +kubebuilder:validation:MinLength=1
	Subject string `json:"subject"`
	// Email is the identity's email claim, when provided.
	// +optional
	Email string `json:"email,omitempty"`
	// DisplayName is the identity's display name, when provided.
	// +optional
	DisplayName string `json:"displayName,omitempty"`
}

// OwnershipChange is one audited ownership change on a WorkItem (ADR-0220 §2), written by the controller into status.
type OwnershipChange struct {
	// Action is claim, assign or transfer.
	Action string `json:"action"`
	// From is the previous owner, when there was one.
	// +optional
	From *PrincipalSnapshot `json:"from,omitempty"`
	// To is the new owner.
	To PrincipalSnapshot `json:"to"`
	// Actor is the authenticated principal that made the change.
	Actor string `json:"actor"`
	// At is when the change was observed.
	At metav1.Time `json:"at"`
}

// WorkItemSpec defines the desired state of WorkItem. Written by humans and sync.
type WorkItemSpec struct {
	// Title of the item.
	Title string `json:"title"`
	// Markdown description.
	// +optional
	Description string `json:"description,omitempty"`
	// Additional team context (Markdown), written by humans only.
	// +optional
	Context string `json:"context,omitempty"`
	// Source the item came from.
	SourceRef LocalRef `json:"sourceRef"`
	// ExternalRef is the item's reference in its Source, when it was synced from one.
	// +optional
	ExternalRef *ExternalRef `json:"externalRef,omitempty"`
	// Workflow that drives the item.
	// +optional
	WorkflowRef *LocalRef `json:"workflowRef,omitempty"`
	// Repositories the item works on.
	// +optional
	RepositoryRefs []LocalRef `json:"repositoryRefs,omitempty"`
	// Revision is the revision the item's runs start from (e.g. a pull request's head); empty means the repository's
	// pinned base. It pins the per-item Workspace's baseRef, so every run of the item reviews that revision (ADR-0129
	// §3). A review reads it read-only and exports nothing.
	// +optional
	// +kubebuilder:validation:Pattern=`^[^-\x00-\x20\x7f][^\x00-\x20\x7f]*$`
	// +kubebuilder:validation:MaxLength=255
	Revision string `json:"revision,omitempty"`
	// Upstream is the item's state in its source as the last sync observed it (ADR-0141): the source's latest revision
	// (a pull request's head) and update time. Sync records it and never moves Revision; a human re-reviews at the
	// latest revision explicitly.
	// +optional
	Upstream *UpstreamState `json:"upstream,omitempty"`
	// Restart asks the engine to re-enter a stage with a fresh round (ADR-0133). A human writes it through the console;
	// the engine handles each id exactly once (status.restartHandled).
	// +optional
	Restart *RestartRequest `json:"restart,omitempty"`
	// Owner is the one accountable human for the item (ADR-0220 §2), a typed principal snapshot. Manual items default
	// to their authenticated creator; synced and existing items stay unassigned until an authorized human claims
	// them. Ownership is never a Kubernetes ownerReference and grants neither namespace access nor approver roles.
	// +optional
	Owner *PrincipalSnapshot `json:"owner,omitempty"`
	// Retry asks the engine to retry one Unit or one failed step (ADR-0178 §2). A human writes it through the console;
	// the engine handles each id exactly once (status.retryHandled).
	// +optional
	Retry *RetryRequest `json:"retry,omitempty"`
}

// RetryRequest is a human's request to retry the smallest unit: one Unit (and the Units downstream of it) or one
// failed step of the item's current stage (ADR-0178 §2).
// +kubebuilder:validation:XValidation:rule="(has(self.unit) ? 1 : 0) + (has(self.step) ? 1 : 0) == 1",message="retry names exactly one of unit or step"
type RetryRequest struct {
	// ID identifies the request; a new id is a new retry.
	// +kubebuilder:validation:MinLength=1
	ID string `json:"id"`
	// Unit is the Unit id to retry; its downstream Units are retried too.
	// +optional
	Unit string `json:"unit,omitempty"`
	// Step is the step of the current stage to retry.
	// +optional
	Step string `json:"step,omitempty"`
}

// RecoveryEntry is one automatic recovery action the engine took (ADR-0178): an infrastructure retry, an agent
// re-attempt or a stall recovery.
type RecoveryEntry struct {
	// Run is the stopped run (or a deterministic stall key) this entry accounts for; an entry is idempotent per run.
	// +optional
	Run     string `json:"run,omitempty"`
	Stage   string `json:"stage,omitempty"`
	Step    string `json:"step,omitempty"`
	Unit    string `json:"unit,omitempty"`
	Attempt int32  `json:"attempt,omitempty"`
	// Class is infrastructure, agent, work or human.
	Class string `json:"class"`
	// Reason is why the stop happened.
	// +optional
	Reason string `json:"reason,omitempty"`
	// Action is what the engine did (e.g. infrastructure-retry, agent-attempt, stall-restart, check-retry).
	// +optional
	Action string `json:"action,omitempty"`
	// At is when the action was recorded.
	// +optional
	At *metav1.Time `json:"at,omitempty"`
}

// RecoveryStop records the classified stop that last stopped the item for a human (ADR-0178 §1).
type RecoveryStop struct {
	// Class is the failure class: human when the item waits on a person.
	Class  string `json:"class"`
	Reason string `json:"reason,omitempty"`
	Action string `json:"action,omitempty"`
	// +optional
	At *metav1.Time `json:"at,omitempty"`
}

// UnitRetryStatus records the round a human Unit retry entered (ADR-0178 §2).
type UnitRetryStatus struct {
	// Round is the stage-visit round the retry entered.
	Round int32 `json:"round"`
}

// UnitRedoStatus is the persisted review redo set of a Unit stage visit (ADR-0179 §3, ADR-0178 §2).
type UnitRedoStatus struct {
	// Stage is the Unit stage the redo applies to.
	Stage string `json:"stage"`
	// Round is the stage-visit round the redo applies to.
	Round int32 `json:"round"`
	// ReportType is the ArtifactType of the triggering review report delivered to each redo attempt.
	// +optional
	ReportType string `json:"reportType,omitempty"`
	// Units are the Unit ids to redo in this visit.
	// +optional
	Units []string `json:"units,omitempty"`
}

// WaitState is the typed state of an item waiting for a child (ADR-0178 §3).
type WaitState struct {
	// Kind is agent, step, unit, check, workspace, approval, clarification or publication.
	Kind string `json:"kind"`
	// Stage and Round identify the stage visit the wait belongs to.
	Stage string `json:"stage,omitempty"`
	Round int32  `json:"round,omitempty"`
	// Step and Unit name the child when the wait is for one.
	// +optional
	Step string `json:"step,omitempty"`
	// +optional
	Unit string `json:"unit,omitempty"`
}

// StallRecord is the newest stall the engine detected and handled (ADR-0178 §3).
type StallRecord struct {
	// Reason says what was missing (a missing output or a missing child).
	Reason string `json:"reason"`
	// Class is the classification the stall was handled as (agent or infrastructure, or human when it exhausted).
	Class  string `json:"class"`
	Action string `json:"action,omitempty"`
	// +optional
	At *metav1.Time `json:"at,omitempty"`
}

// RecoveryStatus is the item's recovery state (ADR-0178): the automatic recovery budget used and its history, the last
// stop that blocked it for a human, and the newest stall detected.
type RecoveryStatus struct {
	// Used is the number of automatic recovery actions (retries and agent attempts) consumed from the item's budget.
	// +optional
	Used int32 `json:"used,omitempty"`
	// History records the automatic recovery actions, oldest first (bounded).
	// +optional
	// +kubebuilder:validation:MaxItems=50
	History []RecoveryEntry `json:"history,omitempty"`
	// LastStop is the stop that last blocked the item for a human, with its class, reason and resuming action.
	// +optional
	LastStop *RecoveryStop `json:"lastStop,omitempty"`
	// Stall is the newest stall the engine detected (ADR-0178 §3).
	// +optional
	Stall *StallRecord `json:"stall,omitempty"`
}

// UpstreamState is what the source last reported for the item (ADR-0141).
type UpstreamState struct {
	// Revision is the source's latest revision (a pull request's head sha); empty for an issue.
	// +optional
	Revision string `json:"revision,omitempty"`
	// UpdatedAt is when the item last changed in the source.
	// +optional
	UpdatedAt *metav1.Time `json:"updatedAt,omitempty"`
	// ObservedAt is when the factory last recorded a change of the upstream state (or refreshed the item).
	// +optional
	ObservedAt *metav1.Time `json:"observedAt,omitempty"`
}

// RestartRequest is a human's request to restart a work item from a stage (ADR-0133). The engine handles it once per id:
// the runs, artifacts, checks and open approvals/clarifications of the restarted and later stages are labelled
// superseded (history kept), and the item re-enters the stage with a fresh round. With a step, the stage restarts at
// that step: its earlier steps keep their live results and are not re-run (ADR-0138).
// +kubebuilder:validation:XValidation:rule="!has(self.step) || has(self.stage)",message="restart.step requires restart.stage"
type RestartRequest struct {
	// ID identifies the request; a new id is a new restart.
	// +kubebuilder:validation:MinLength=1
	ID string `json:"id"`
	// Stage to re-enter; empty means the workflow's first stage.
	// +optional
	Stage string `json:"stage,omitempty"`
	// Step of the stage to restart at; empty means its first step (ADR-0138).
	// +optional
	Step string `json:"step,omitempty"`
	// Reason says why the restart was requested; the engine shows it as the item's message (an automatic re-review,
	// ADR-0211). Empty for a human's restart.
	// +optional
	// +kubebuilder:validation:MaxLength=256
	Reason string `json:"reason,omitempty"`
}

// CheckSummary records the check a stage ran and its result, so the gate (and later the UI) shows the evidence behind
// the routing decision (ADR-0103 §4).
type CheckSummary struct {
	// Name is the Repository.spec.checks entry that ran.
	Name string `json:"name"`
	// Result is the check's verdict.
	Result CheckResult `json:"result"`
	// EvidenceRef is the name of the CheckRun that holds the evidence.
	EvidenceRef string `json:"evidenceRef,omitempty"`
}

// PullRequestStatus is the pull request an item's publish opened (ADR-0161): every later publish pushes to its branch,
// and the item waits on it for review feedback until it is merged or closed.
type PullRequestStatus struct {
	// Number is the pull request's number in the source.
	Number int64 `json:"number"`
	// URL is the pull request's web URL.
	// +optional
	URL string `json:"url,omitempty"`
	// Branch is the head branch the factory pushes the item's candidate to.
	// +optional
	Branch string `json:"branch,omitempty"`
	// Head is the commit the factory last pushed to the branch.
	// +optional
	Head string `json:"head,omitempty"`
	// State is the pull request's last observed state: open, merged or closed.
	// +optional
	State string `json:"state,omitempty"`
	// SeenReviewID and SeenCommentID are the newest review and review-comment ids a feedback round has taken
	// (high-water marks), so the same feedback never starts a second round.
	// +optional
	SeenReviewID int64 `json:"seenReviewId,omitempty"`
	// +optional
	SeenCommentID int64 `json:"seenCommentId,omitempty"`
	// FeedbackRound is the round a detected feedback round's first stage runs in (ADR-0164): when the item is back at
	// the watch gate, the seen marks are raised to the newest ids of that stage's pr-context snapshots from this round
	// on (what triage read), then it is cleared.
	// +optional
	FeedbackRound int32 `json:"feedbackRound,omitempty"`
}

// ReviewFollowUpStatus is the review-follow-up watcher's record of a reviewed pull request (ADR-0172).
type ReviewFollowUpStatus struct {
	// ReviewedRevision is the revision the last round reviewed; the next round's review delta starts there.
	// +optional
	ReviewedRevision string `json:"reviewedRevision,omitempty"`
	// RepliesSince is the reply mark the current round compares against: a human reply above it awaits the factory.
	// +optional
	RepliesSince int64 `json:"repliesSince,omitempty"`
	// SeenCommentID is the newest thread comment id a round has taken (high-water mark), so a reply starts one round.
	// +optional
	SeenCommentID int64 `json:"seenCommentId,omitempty"`
	// PendingHead is the head a recorded round re-pins spec.revision to; set before the re-pin and cleared when the
	// round is entered, so a failed write after it resumes the same round.
	// +optional
	PendingHead string `json:"pendingHead,omitempty"`
}

// FanOutFamilies is the family set one round of an `each-family` fan-out step runs every branch on (ADR-0207).
type FanOutFamilies struct {
	Stage string `json:"stage"`
	Step  string `json:"step"`
	Round int32  `json:"round"`
	// Families in pool order; empty when no pool was available (every branch runs once, unpinned).
	// +optional
	Families []string `json:"families,omitempty"`
	// Diversity is met with two or more families, else unmet.
	// +optional
	Diversity ModelDiversity `json:"diversity,omitempty"`
	// +optional
	Reason string `json:"reason,omitempty"`
}

// WorkItemStatus defines the observed state of WorkItem. Written only by the controller.
type WorkItemStatus struct {
	// phase of the item.
	// +optional
	Phase WorkItemPhase `json:"phase,omitempty"`
	// observedGeneration is the spec generation this status reflects.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
	// stage is the current workflow stage.
	// +optional
	Stage string `json:"stage,omitempty"`
	// round is a monotonic counter incremented on every stage (re-)entry; part of idempotency keys.
	// +optional
	Round int32 `json:"round,omitempty"`
	// lastOutcome is the outcome the previous stage reported, used by a decision gate to route.
	// +optional
	LastOutcome string `json:"lastOutcome,omitempty"`
	// candidateCommit is the item's latest candidate commit (an agent run's ingested exportRef); a check gate verifies
	// it (ADR-0103 §3).
	// +optional
	CandidateCommit string `json:"candidateCommit,omitempty"`
	// lastCheck is the check the last check gate ran and its result.
	// +optional
	LastCheck *CheckSummary `json:"lastCheck,omitempty"`
	// startStep is the step the current stage visit starts at after a step restart (ADR-0138): the stage's earlier
	// steps reuse their latest live runs. Cleared on every other stage entry.
	// +optional
	StartStep string `json:"startStep,omitempty"`
	// pullRequest is the pull request the item's publish opened and the factory watches for feedback (ADR-0161).
	// +optional
	PullRequest *PullRequestStatus `json:"pullRequest,omitempty"`
	// reviewFollowUp is the state of a pull request review's follow-up rounds (ADR-0172): what the last round reviewed
	// and which replies it took.
	// +optional
	ReviewFollowUp *ReviewFollowUpStatus `json:"reviewFollowUp,omitempty"`
	// fanOutFamilies are the family sets the item's `each-family` fan-out steps expanded over, one per stage/step (the
	// newest round), resolved once when the round's fan-out started so a reconcile never re-expands it (ADR-0207).
	// +optional
	FanOutFamilies []FanOutFamilies `json:"fanOutFamilies,omitempty"`
	// restartHandled is the id of the last spec.restart the engine handled (ADR-0133).
	// +optional
	RestartHandled string `json:"restartHandled,omitempty"`
	// retryHandled is the id of the last spec.retry the engine handled (ADR-0178 §2).
	// +optional
	RetryHandled string `json:"retryHandled,omitempty"`
	// recovery is the item's recovery budget, history, last human stop and newest stall (ADR-0178).
	// +optional
	Recovery *RecoveryStatus `json:"recovery,omitempty"`
	// unitRetry marks a round entered by a human Retry of one Unit (ADR-0178 §2): the transposed target Unit was
	// superseded for this round, so the normal Unit ledger applies (other ready Units are kept, not treated as a review
	// re-entry that redoes every Unit).
	// +optional
	UnitRetry *UnitRetryStatus `json:"unitRetry,omitempty"`
	// unitRedo is the set of Units a review re-entry of the Unit stage is redoing (ADR-0179 §3), persisted so a human
	// Retry during the redo keeps the remaining set and the triggering report (ADR-0178 §2).
	// +optional
	UnitRedo *UnitRedoStatus `json:"unitRedo,omitempty"`
	// waiting is the typed wait state the engine last entered (ADR-0178 §3): the stall check derives a missing child
	// from this, never from message text. Cleared when the item moves on.
	// +optional
	Waiting *WaitState `json:"waiting,omitempty"`
	// message explains the current state.
	// +optional
	Message string `json:"message,omitempty"`
	// lastActivityAt is when phase, stage, round or message last changed (ADR-0212); bookkeeping status writes leave
	// it alone. The board orders by it.
	// +optional
	LastActivityAt *metav1.Time `json:"lastActivityAt,omitempty"`
	// ownerHistory is the audited history of ownership changes (ADR-0220 §2), newest last.
	// +optional
	OwnerHistory []OwnershipChange `json:"ownerHistory,omitempty"`
	// conditions represent the current state of the WorkItem resource.
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status

// WorkItem is the Schema for the workitems API.
type WorkItem struct {
	metav1.TypeMeta `json:",inline"`

	// metadata is a standard object metadata
	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`

	// spec defines the desired state of WorkItem
	// +required
	Spec WorkItemSpec `json:"spec"`

	// status defines the observed state of WorkItem
	// +optional
	Status WorkItemStatus `json:"status,omitzero"`
}

// +kubebuilder:object:root=true

// WorkItemList contains a list of WorkItem
type WorkItemList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitzero"`
	Items           []WorkItem `json:"items"`
}

func init() {
	SchemeBuilder.Register(func(s *runtime.Scheme) error {
		s.AddKnownTypes(SchemeGroupVersion, &WorkItem{}, &WorkItemList{})
		return nil
	})
}
