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

// GateRoute is where a gate sends the item for one outcome.
type GateRoute struct {
	// Next is the stage to go to.
	// +optional
	Next string `json:"next,omitempty"`
	// End finishes the item.
	// +optional
	End bool `json:"end,omitempty"`
	// Close finishes the item as Closed rather than Done (e.g. its pull request was closed unmerged, ADR-0161).
	// +optional
	Close bool `json:"close,omitempty"`
}

// ApproverSpec is a gate approver (ADR-0117 §5): a role that may decide, or a named individual. A human-approval-like
// gate's approvers are role-based (`[{ role }]`); a bare name is allowed for a specific person.
type ApproverSpec struct {
	// Role is the role that may decide (e.g. tech-lead).
	// +optional
	Role string `json:"role,omitempty"`
	// Name is a named individual who may decide, when no role is given.
	// +optional
	Name string `json:"name,omitempty"`
}

// GateSpec gates a stage.
type GateSpec struct {
	// Type is a registered gate evaluator type (ADR-0117 §5); the built-in types are automated, decision,
	// human-approval, check, verification-plan-review, verified-checks, unit-progress, verification-candidate-review,
	// ticket-publication (the service desk's publication review) and retrospective-review (the retrospective's proposal
	// challenge), both human reviews (ADR-0129 §2). A type with no registered evaluator is rejected at compile time.
	Type string `json:"type"`
	// Routes maps an outcome to where the item goes.
	// +optional
	Routes map[string]GateRoute `json:"routes,omitempty"`
	// Approvers are the roles (or named individuals) required for a human-approval-like gate.
	// +optional
	Approvers []ApproverSpec `json:"approvers,omitempty"`
	// Criteria are the review criteria shown to the human approver at a human-approval-like gate (ADR-0117 §5).
	// +optional
	Criteria []string `json:"criteria,omitempty"`
	// OnReject is where a rejected human-approval gate sends the item.
	// +optional
	OnReject *GateRoute `json:"onReject,omitempty"`
	// Check names a Repository.spec.checks entry a `check` gate runs against the item's candidate commit.
	// +optional
	Check string `json:"check,omitempty"`
	// SettleSeconds is a watch gate's quiet period (ADR-0164): new feedback starts a round only once no newer feedback
	// has arrived for this long, so a burst of comments is one round. Default 120; only a watch gate may set it.
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=86400
	// +optional
	SettleSeconds *int32 `json:"settleSeconds,omitempty"`
	// PolicyRefs name ApprovalPolicies that may auto-approve a human-decided gate (ADR-0180); absent, a human decides.
	// +optional
	PolicyRefs []string `json:"policyRefs,omitempty"`
}

// FanOutBranchSpec is one branch of a fan-out step (ADR-0170 §1): a specialist that runs as its own AgentRun on the
// step's inputs.
type FanOutBranchSpec struct {
	// Name is unique within the step; it names the branch's run and its findings, and the judge cites it.
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`
	// +kubebuilder:validation:MaxLength=40
	Name string `json:"name"`
	// AgentRef is the agent the branch runs.
	AgentRef LocalRef `json:"agentRef"`
	// SkillRefs are the skills the branch's run may load.
	// +optional
	SkillRefs []LocalRef `json:"skillRefs,omitempty"`
	// Model is the tier the branch requests (rule 17); absent, the agent's tier applies.
	// +optional
	Model *AgentModel `json:"model,omitempty"`
	// Focus is a short instruction appended to the branch's task.
	// +kubebuilder:validation:MaxLength=1000
	// +optional
	Focus string `json:"focus,omitempty"`
}

// FanOutSpec makes a step run several branches in parallel on the same inputs (ADR-0170 §1/§2). Every branch publishes
// one artifact of Output; the next ordinary step (the judge) reads them all through an `inputsFrom` with `all: true`.
type FanOutSpec struct {
	// Source is the registered branch source (rule 4); only `static` (the Branches list) exists. Default static.
	// +optional
	Source string `json:"source,omitempty"`
	// MaxParallel bounds the step's concurrently running branches (default 4); the manager's --max-concurrent-branches
	// bounds them globally.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=16
	// +optional
	MaxParallel *int32 `json:"maxParallel,omitempty"`
	// Output is the ArtifactType each branch publishes (e.g. branch-findings).
	Output string `json:"output"`
	// Branches are the static branches.
	// +kubebuilder:validation:MaxItems=16
	// +optional
	Branches []FanOutBranchSpec `json:"branches,omitempty"`
}

// StepInputSpec selects every artifact of a type a named step of the stage produced in its newest round (ADR-0170 §1):
// a judge reads all its fan-out step's branch outputs, one file per branch.
// +kubebuilder:validation:XValidation:rule="self.all == true",message="only all: true is supported"
type StepInputSpec struct {
	// Type is the ArtifactType.
	Type string `json:"type"`
	// From is an earlier fan-out step of the same stage.
	From string `json:"from"`
	// All selects every branch's artifact (required: true).
	All bool `json:"all"`
}

// StepModel is a step's model request (ADR-0181 §2/§4): a tier and a relation to other runs' model families, never a
// vendor or a model (rule 17).
type StepModel struct {
	// Tier is the model tier the step requests; absent, the agent's tier applies.
	// +optional
	Tier string `json:"tier,omitempty"`
	// DifferFrom names stages (or stage/step) whose runs' model families this step's runs avoid when another family
	// is configured (ADR-0181 §2). Unmet is a warning, never a block.
	// +optional
	DifferFrom []string `json:"differFrom,omitempty"`
	// Spread varies a fan-out step's branches over the pool's families: `families` assigns them round-robin (ADR-0181
	// §4, ADR-0188 §1); `each-family` runs every branch once per family (ADR-0207).
	// +kubebuilder:validation:Enum=families;each-family
	// +optional
	Spread string `json:"spread,omitempty"`
}

// StageStepSpec is one ordered step within a stage (ADR-0117 §3). Each step is its own AgentRun with its own agent,
// skills, inputs and outputs; the stage's steps run in order, and the last step's outcome feeds the stage's gate. A
// fan-out step (ADR-0170) runs its branches in parallel instead of one agent.
// +kubebuilder:validation:XValidation:rule="has(self.agentRef) != has(self.fanOut)",message="a step declares exactly one of agentRef or fanOut"
// +kubebuilder:validation:XValidation:rule="!has(self.model) || !has(self.model.spread) || has(self.fanOut)",message="model.spread is only for a fan-out step (ADR-0188 §3)"
// +kubebuilder:validation:XValidation:rule="!has(self.model) || !has(self.model.spread) || self.model.spread != 'each-family' || has(self.model.tier)",message="model.spread each-family needs model.tier (ADR-0207)"
type StageStepSpec struct {
	// Name is unique within the stage.
	Name string `json:"name"`
	// AgentRef is the agent the step runs. Every ordinary step must name its agent: the compiler rejects a step with
	// neither agentRef nor fanOut (a step never inherits the stage's agent), so a step's AgentRun always has an agent.
	// +optional
	AgentRef *LocalRef `json:"agentRef,omitempty"`
	// FanOut runs the step as parallel branches instead of one agent (ADR-0170).
	// +optional
	FanOut *FanOutSpec `json:"fanOut,omitempty"`
	// InputsFrom are inputs selected from an earlier fan-out step of the stage (ADR-0170 §1), delivered beside Inputs.
	// +optional
	InputsFrom []StepInputSpec `json:"inputsFrom,omitempty"`
	// SkillRefs are the skills the step's run may load; they override the agent's own skillRefs for this step.
	// +optional
	SkillRefs []LocalRef `json:"skillRefs,omitempty"`
	// Model is the model tier the step requests and its diversity constraint (never a vendor or model name; AGENTS.md
	// rule 17); the tier overrides the agent's for this step.
	// +optional
	Model *StepModel `json:"model,omitempty"`
	// Inputs are the ArtifactType names the step consumes (ADR-0118 §4); they override the stage's inputs.
	// +optional
	Inputs []string `json:"inputs,omitempty"`
	// Outputs are the ArtifactType names the step must produce (ADR-0113 §5); they override the stage's outputs.
	// +optional
	Outputs []string `json:"outputs,omitempty"`
	// Outcomes are the structured outcomes the step may report; they feed the stage's gate (ADR-0117 §3). The engine
	// delivers them in the step's task (so the agent is told them) and rejects a run that reports an outcome outside
	// the list.
	// +optional
	Outcomes []string `json:"outcomes,omitempty"`
	// MaxSteps is the step's model-step budget (ADR-0118 §2); it overrides the agent's own budget for this step. When
	// neither is set the factory default applies. A step that researches and produces several schema-typed outputs
	// needs more than a short default.
	// +kubebuilder:validation:Minimum=1
	// +optional
	MaxSteps *int32 `json:"maxSteps,omitempty"`
}

// LoopWhenSpec is the signal a stage's loop fires on (ADR-0156): exactly one of a step outcome or a check result.
// Signals resolve through a registry; `publish: failed` and `gate: rejected` are seams.
// +kubebuilder:validation:XValidation:rule="(has(self.outcome) ? 1 : 0) + (has(self.check) ? 1 : 0) == 1",message="a loop fires on exactly one signal: outcome or check"
type LoopWhenSpec struct {
	// Outcome the step must report for the loop to fire.
	// +optional
	Outcome string `json:"outcome,omitempty"`
	// Check fires the loop when a check of the block fails (`failed`; ADR-0156).
	// +optional
	// +kubebuilder:validation:Enum=failed
	Check string `json:"check,omitempty"`
}

// StageLoopSpec bounds a stage's loop (ADR-0117 §4, ADR-0156): when its signal fires, the block is redone — the stage
// (or, on a Unit stage, only the failed Unit) or, with goto, the named stage — at most maxAttempts times; exhaustion
// blocks the item for a human, never silently.
type StageLoopSpec struct {
	// When is the signal the loop fires on.
	// +optional
	When *LoopWhenSpec `json:"when,omitempty"`
	// Goto is the stage the item returns to; absent redoes the block the loop is declared on.
	// +optional
	Goto string `json:"goto,omitempty"`
	// MaxAttempts is the maximum number of times the loop may send the item back (>= 1).
	// +kubebuilder:validation:Minimum=1
	MaxAttempts int32 `json:"maxAttempts"`
}

// PublishEffectSpec is one publish effect of a stage (ADR-0129 §1): a registered effect type. The engine builds the
// standard OutboxMessage and the effect supplies the action and payload; the outbox delivers it (rule 7). An effect
// type with no registered implementation is rejected at compile time, exactly like a gate type.
type PublishEffectSpec struct {
	// Type is a registered publish-effect type; the built-in types are pullRequest, issue, prReview and reply. A type
	// with no registered implementation is rejected at compile time.
	Type string `json:"type"`
	// ArtifactRef is the ArtifactType name the effect publishes (issue/prReview/reply), resolved by the engine to the
	// item's newest non-superseded artifact of that type. Empty for a pullRequest effect (it publishes the item's
	// exported commit).
	// +optional
	ArtifactRef string `json:"artifactRef,omitempty"`
	// ReviewStage names an earlier human-approval stage that authorizes this effect (ADR-0084): the effect is enqueued
	// only after that stage's gate approved.
	// +optional
	ReviewStage string `json:"reviewStage,omitempty"`
	// TargetRef names the Source the effect publishes to; empty means the item's own source.
	// +optional
	TargetRef *LocalRef `json:"targetRef,omitempty"`
	// Draft opens the pull request as a draft (pullRequest).
	// +optional
	Draft bool `json:"draft,omitempty"`
	// Base is the branch the pull request targets; empty means the repository's default branch (pullRequest).
	// +optional
	Base string `json:"base,omitempty"`
}

// PublishSpec is a stage's publish effects (ADR-0129 §1): the outbound effects the engine enqueues once the stage's
// work has succeeded and its gate has passed. Each effect is a registered type; the outbox delivers them (rule 7).
type PublishSpec struct {
	// Effects are the stage's publish effects.
	// +kubebuilder:validation:MinItems=1
	Effects []PublishEffectSpec `json:"effects"`
}

// StageSpec is one stage of a workflow.
type StageSpec struct {
	// Name is unique within the workflow.
	Name string `json:"name"`
	// AgentRef, when set, runs one agent step for this stage.
	// +optional
	AgentRef *LocalRef `json:"agentRef,omitempty"`
	// Steps are the stage's ordered steps (ADR-0117 §3). When present, the engine runs one AgentRun per step, in
	// order, each with its own agent, skills, inputs and outputs. A stage with no steps keeps the single-agent
	// behaviour (agentRef/outputs/inputs).
	// +optional
	Steps []StageStepSpec `json:"steps,omitempty"`
	// Inputs are the ArtifactType names the stage consumes (ADR-0118 §4): the run delivers the item's artifacts of
	// those types as readable files with a short index, so the agent reads them on demand. A step's own inputs override
	// these.
	// +optional
	Inputs []string `json:"inputs,omitempty"`
	// Outputs are the ArtifactType names the stage's run must produce (ADR-0113 §5). The run job carries each type's
	// format and JSON Schema to the agent, so it is told the required shape; the controller still validates the output.
	// A step's own outputs override these.
	// +optional
	Outputs []string `json:"outputs,omitempty"`
	// Gate, when set, gates the stage.
	// +optional
	Gate *GateSpec `json:"gate,omitempty"`
	// Publish, when set, is the stage's list of publish effects (ADR-0129 §1): the engine enqueues each outbound effect
	// once the stage's work has succeeded and its gate has passed, and the outbox delivers them (rule 7).
	// +optional
	Publish *PublishSpec `json:"publish,omitempty"`
	// Loop, when set, returns the item to a stage when a step's outcome matches, bounded by maxAttempts (ADR-0117 §4).
	// +optional
	Loop *StageLoopSpec `json:"loop,omitempty"`
	// Requires makes the stage run only when its required inputs are available for the item; otherwise the item
	// follows `otherwise` without running the stage (ADR-0196 §7), e.g. nothing accepted means nothing to implement.
	// +optional
	Requires *StageRequirement `json:"requires,omitempty"`
}

// WorkflowPhase groups stages.
type WorkflowPhase struct {
	Name   string      `json:"name"`
	Stages []StageSpec `json:"stages"`
}

// UnitExecutionSpec names the stage that implements the plan's Units one at a time (ADR-0114 §2). It is data on the
// workflow, so a new flow needs no code (AGENTS.md rule 4).
type UnitExecutionSpec struct {
	// Stage is the workflow stage that implements the plan's Units one at a time.
	Stage string `json:"stage"`
	// Manifest is the ArtifactType name of the Units manifest; defaults to "units-of-work".
	// +optional
	Manifest string `json:"manifest,omitempty"`
	// Result is the ArtifactType name of a Unit attempt's result; defaults to "unit-result".
	// +optional
	Result string `json:"result,omitempty"`
}

// RecoverySpec tunes the engine's recovery bounds for a workflow (ADR-0178).
type RecoverySpec struct {
	// MaxInfraRetries bounds how often an infrastructure stop retries the same attempt; default 2.
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=20
	// +optional
	MaxInfraRetries *int32 `json:"maxInfraRetries,omitempty"`
	// Budget bounds the item's automatic retries plus agent attempts across every stage; default 10.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=100
	// +optional
	Budget *int32 `json:"budget,omitempty"`
}

// WorkflowSpec is the desired state of a Workflow.
type WorkflowSpec struct {
	// Phases hold the ordered stages.
	// +kubebuilder:validation:MinItems=1
	Phases []WorkflowPhase `json:"phases"`
	// UnitExecution, when set, makes the named stage implement the plan's Units one at a time, each proven by its
	// unit-result and readiness checks, and leaves the stage only when every Unit is ready (ADR-0114 §2/§4).
	// +optional
	UnitExecution *UnitExecutionSpec `json:"unitExecution,omitempty"`
	// Recovery tunes the item recovery bounds (ADR-0178): maxInfraRetries (default 2) and the recovery budget (default
	// 10). Absent, the defaults apply.
	// +optional
	Recovery *RecoverySpec `json:"recovery,omitempty"`
}

// +kubebuilder:object:root=true

// Workflow is a definition: the stages an item passes through and the gates between them.
type Workflow struct {
	metav1.TypeMeta `json:",inline"`

	// metadata is a standard object metadata
	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`

	// spec defines the desired state of Workflow
	// +required
	Spec WorkflowSpec `json:"spec"`
}

// +kubebuilder:object:root=true

// WorkflowList contains a list of Workflow
type WorkflowList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitzero"`
	Items           []Workflow `json:"items"`
}

func init() {
	SchemeBuilder.Register(func(s *runtime.Scheme) error {
		s.AddKnownTypes(SchemeGroupVersion, &Workflow{}, &WorkflowList{})
		return nil
	})
}

// StageRequirement is a stage's precondition on its inputs (ADR-0196 §7).
type StageRequirement struct {
	// Inputs are input types that must be available (a live artifact, or a produced input that has content).
	// +kubebuilder:validation:MinItems=1
	Inputs []string `json:"inputs"`
	// Otherwise is where the item goes when an input is unavailable: next, end (Done) or close (Closed).
	Otherwise GateRoute `json:"otherwise"`
	// Message is the item's message when the stage is skipped.
	// +optional
	Message string `json:"message,omitempty"`
}
