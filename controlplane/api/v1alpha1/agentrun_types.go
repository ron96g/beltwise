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

// RunPhase is the lifecycle phase of an AgentRun.
// +kubebuilder:validation:Enum=Pending;Running;Succeeded;Failed
type RunPhase string

const (
	RunPending   RunPhase = "Pending"
	RunRunning   RunPhase = "Running"
	RunSucceeded RunPhase = "Succeeded"
	RunFailed    RunPhase = "Failed"
)

// RunRoundLabel is the label the engine puts on every AgentRun it creates, carrying the item's stage-visit round. It
// makes the loop's attempt count a durable property of the run (ADR-0117 §4), derived from the resource rather than
// parsed from the run's name, so the bound does not depend on the naming scheme (rule 6) and is never held in memory.
const RunRoundLabel = "factory.ai-dlc.io/round"

// RunAttemptLabel is a Unit run's attempt number within its round (ADR-0156); absent means 1.
const RunAttemptLabel = "factory.ai-dlc.io/attempt"

// Seed pins the code state a run works on.
type Seed struct {
	// Repository name (a Repository definition).
	Repository string `json:"repository"`
	// Commit the run starts from.
	Commit string `json:"commit"`
	// Path is the factory-materialized workspace for this repository (ADR-0102). When set, the run's sandbox prepares
	// a fresh writable checkout of it at the pinned commit as the run's working tree (ADR-0121).
	// +optional
	Path string `json:"path,omitempty"`
}

// AgentRunSpec defines the desired state of AgentRun — the job the data plane executes.
type AgentRunSpec struct {
	// ModelSelection is the run's model-family constraint, recorded by the engine when it creates the run (ADR-0181
	// §2): the families to avoid and the fan-out spread slot. The AgentRun controller chooses the model from it once.
	// +optional
	ModelSelection *RunModelSelection `json:"modelSelection,omitempty"`
	// WorkItem this run belongs to.
	WorkItemRef LocalRef `json:"workItemRef"`
	// Agent definition to run.
	AgentRef LocalRef `json:"agentRef"`
	// Skills the run may use.
	// +optional
	SkillRefs []LocalRef `json:"skillRefs,omitempty"`
	// Inputs are the ArtifactType names the run consumes (ADR-0118 §4). The controller resolves the item's artifacts of
	// those types and delivers them in the run job as readable files with a short index, never inlined.
	// +optional
	Inputs []string `json:"inputs,omitempty"`
	// Workflow stage this run belongs to.
	Stage string `json:"stage"`
	// Step within the stage.
	Step string `json:"step"`
	// Unit is the Unit id this run implements, when the run is a Unit-implementing attempt (ADR-0114 §2). The run job
	// carries it to the data plane so it knows which Unit it implements.
	// +optional
	Unit string `json:"unit,omitempty"`
	// FanOut marks a branch run of a fan-out step (ADR-0170 §2): read-only, its export is never ingested.
	// +optional
	FanOut *RunFanOut `json:"fanOut,omitempty"`
	// InputsFrom are inputs selected from an earlier fan-out step (ADR-0170 §1): every branch's artifact of the type.
	// +optional
	InputsFrom []StepInputSpec `json:"inputsFrom,omitempty"`
	// Model tier the run requests (never a vendor or model name; AGENTS.md rule 17).
	// +optional
	ModelTier string `json:"modelTier,omitempty"`
	// Task is the prompt the run executes — e.g. the question an in-site chat asks an agent (ADR-0107 §4).
	// +optional
	Task string `json:"task,omitempty"`
	// Outputs are the ArtifactType names the run must produce (ADR-0113 §5). The controller resolves each to its
	// format and JSON Schema and delivers them in the run job, so the agent is told the required shape.
	// +optional
	Outputs []string `json:"outputs,omitempty"`
	// Outcomes are the step's declared outcomes (ADR-0117 §3). Delivered in the run job so the data plane requires the
	// run's `finish` to report one of them: a step that declares outcomes never completes with an invented verdict.
	// +optional
	Outcomes []string `json:"outcomes,omitempty"`
	// Tool names the run may call, narrowing the agent's tools (least privilege).
	// +optional
	Tools []string `json:"tools,omitempty"`
	// Code the run works on.
	// +optional
	Seeds []Seed `json:"seeds,omitempty"`
	// Maximum agent steps before the run must finish.
	// +kubebuilder:validation:Minimum=1
	// +optional
	MaxSteps int32 `json:"maxSteps,omitempty"`
	// Wall-clock budget for the run.
	// +kubebuilder:validation:Minimum=1
	// +optional
	TTLSeconds int32 `json:"ttlSeconds,omitempty"`
}

// RunFanOut names the fan-out step and branch a run belongs to (ADR-0170 §2).
type RunFanOut struct {
	// Step is the fan-out step.
	Step string `json:"step"`
	// Branch is the declared branch's name.
	Branch string `json:"branch"`
	// Family is the model family an `each-family` fan-out pinned this run of the branch to (ADR-0207); empty otherwise.
	// +optional
	Family string `json:"family,omitempty"`
}

// RunModelSelection is a run's model-family constraint (ADR-0181 §2, ADR-0188 §1).
type RunModelSelection struct {
	// DifferFrom are the step's differFrom references, kept for the reason recorded with the choice.
	// +optional
	DifferFrom []string `json:"differFrom,omitempty"`
	// AvoidFamilies are the families the referenced runs actually used (their status.model.family).
	// +optional
	AvoidFamilies []string `json:"avoidFamilies,omitempty"`
	// Spread assigns this run to the Slot-th remaining family, round-robin (a fan-out branch).
	// +optional
	Spread bool `json:"spread,omitempty"`
	// Slot is the branch's declaration index within its fan-out step.
	// +optional
	Slot int32 `json:"slot,omitempty"`
	// Family pins this run to one family of an `each-family` fan-out (ADR-0207).
	// +optional
	Family string `json:"family,omitempty"`
	// Families is the family set the fan-out expanded over, recorded once when it started (ADR-0207).
	// +optional
	Families []string `json:"families,omitempty"`
}

// ModelDiversity states whether a run's model-family constraint was met (ADR-0181 §3).
// +kubebuilder:validation:Enum=met;unmet;unconstrained
type ModelDiversity string

const (
	DiversityMet           ModelDiversity = "met"
	DiversityUnmet         ModelDiversity = "unmet"
	DiversityUnconstrained ModelDiversity = "unconstrained"
)

// RunModel is the concrete model the control plane chose for a run, once, before it started (ADR-0181 §2/§3). The
// model proxy routes the run's token to it.
type RunModel struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
	Family   string `json:"family"`
	Tier     string `json:"tier"`
	// API is the upstream API the proxy reaches the model through (ADR-0189 §4); empty means chat-completions.
	// +optional
	API string `json:"api,omitempty"`
	// +optional
	Diversity ModelDiversity `json:"diversity,omitempty"`
	// Reason explains an unmet or met constraint.
	// +optional
	Reason string `json:"reason,omitempty"`
}

// AgentRunResult is the run's structured outcome, taken from the (untrusted) finish payload.
type AgentRunResult struct {
	// Outcome is the structured verdict the run reported, e.g. pass, fail, changes-requested.
	// +optional
	Outcome string `json:"outcome,omitempty"`
	// Summary is a human-readable summary.
	// +optional
	Summary string `json:"summary,omitempty"`
	// Questions the run asked, if it needs a human.
	// +optional
	Questions []string `json:"questions,omitempty"`
}

// DefinitionVersion is one definition a run was delivered, identified by the hash of the content it delivered.
type DefinitionVersion struct {
	// kind is Agent or Skill.
	// +kubebuilder:validation:Enum=Agent;Skill
	Kind string `json:"kind"`
	// name is the definition's metadata.name.
	Name string `json:"name"`
	// hash is the first 12 hex digits of the SHA-256 of the delivered content.
	Hash string `json:"hash"`
}

// AgentRunStatus defines the observed state of AgentRun. Written only by the controller (AGENTS.md rule 5).
type AgentRunStatus struct {
	// Isolation is the isolation the run's sandbox effectively got (ADR-0198 §4).
	// +optional
	Isolation *IsolationStatus `json:"isolation,omitempty"`
	// Image is the container image the run's agent ran in: the sandbox profile's image, else the runner image (ADR-0205).
	// +optional
	Image string `json:"image,omitempty"`
	// Model is the model chosen for the run (ADR-0181 §3); nil when no pool is configured or the run has no tier.
	// +optional
	Model *RunModel `json:"model,omitempty"`
	// phase of the run.
	// +optional
	Phase RunPhase `json:"phase,omitempty"`
	// FailureClass classifies a stop that did not deliver the result the stage needs (ADR-0178): infrastructure (the
	// sandbox, backend or workspace failed), agent (the agent did not deliver: step budget, no finish, a declared
	// output missing or rejected) or human (blocked, waiting on a person). Empty while the run is healthy.
	// +optional
	// +kubebuilder:validation:Enum=infrastructure;agent;work;human
	FailureClass string `json:"failureClass,omitempty"`
	// change is what the run's export changed relative to its base: counts and the changed paths, never content
	// (ADR-0153). Absent when the run exported nothing.
	// +optional
	Change *ChangeSummary `json:"change,omitempty"`
	// observedGeneration is the spec generation this status reflects.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
	// baseCommit is the commit the run's checkout started at — the item's candidate resolved at run START, or the seed's
	// pinned base when the item had no candidate (ADR-0127). It is written once, when the run starts, and never changes:
	// the run is not re-based once its directory exists (rule 6). Empty when the run had no pinned code state.
	// +optional
	BaseCommit string `json:"baseCommit,omitempty"`
	// executor that ran the run, e.g. "bwrap@1".
	// +optional
	Executor string `json:"executor,omitempty"`
	// feedback names the submitted Feedback notes delivered to this run (ADR-0140 §3). A note listed by a succeeded,
	// non-superseded run is addressed and is not delivered again.
	// +optional
	Feedback []string `json:"feedback,omitempty"`
	// inputArtifacts names the Artifacts delivered to this run as its declared inputs, recorded once when it starts
	// (rule 14). The console derives from it whether a run read an older version of an input, e.g. the signal (ADR-0175).
	// +optional
	InputArtifacts []string `json:"inputArtifacts,omitempty"`
	// definitions are the definition versions the run was delivered — its Agent, subagents and Skills, each with a
	// content hash — recorded once when it starts, so metrics compare per definition version (ADR-0196 §4).
	// +optional
	Definitions []DefinitionVersion `json:"definitions,omitempty"`
	// exportRef is the ingested candidate commit, when the run produced one.
	// +optional
	ExportRef string `json:"exportRef,omitempty"`
	// message explains a non-terminal phase (e.g. why the run is Waiting).
	// +optional
	Message string `json:"message,omitempty"`
	// result is the run's structured outcome (untrusted; validated by the controller).
	// +optional
	Result *AgentRunResult `json:"result,omitempty"`
	// conditions represent the current state of the AgentRun resource.
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status

// AgentRun is the Schema for the agentruns API.
type AgentRun struct {
	metav1.TypeMeta `json:",inline"`

	// metadata is a standard object metadata
	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`

	// spec defines the desired state of AgentRun
	// +required
	Spec AgentRunSpec `json:"spec"`

	// status defines the observed state of AgentRun
	// +optional
	Status AgentRunStatus `json:"status,omitzero"`
}

// +kubebuilder:object:root=true

// AgentRunList contains a list of AgentRun
type AgentRunList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitzero"`
	Items           []AgentRun `json:"items"`
}

func init() {
	SchemeBuilder.Register(func(s *runtime.Scheme) error {
		s.AddKnownTypes(SchemeGroupVersion, &AgentRun{}, &AgentRunList{})
		return nil
	})
}

// ChangeSummary is a diff's shape without its content (ADR-0153): `git diff --numstat` of a run's base..export.
type ChangeSummary struct {
	// Files is the number of changed files.
	Files int `json:"files"`
	// Added and Deleted are the changed lines (binary files count 0).
	Added   int `json:"added"`
	Deleted int `json:"deleted"`
	// Paths are the changed files' repository paths (bounded; Truncated when more).
	// +optional
	// +kubebuilder:validation:MaxItems=200
	Paths []string `json:"paths,omitempty"`
	// Truncated reports that Paths lists only the first files.
	// +optional
	Truncated bool `json:"truncated,omitempty"`
}

// CheckCommit is the commit a check created from this run runs against: the run's export when it produced one (the
// code the run changed), else its resolved base — its candidate or the pinned base (ADR-0128 §1). A run that changed
// nothing therefore still has a commit to check, so a no-op re-implement's readiness check runs and can pass (ADR-0122
// §2, ADR-0114 §3). The engine and the console both match a Unit's checks by it.
func (s AgentRunStatus) CheckCommit() string {
	if s.ExportRef != "" {
		return s.ExportRef
	}
	return s.BaseCommit
}
