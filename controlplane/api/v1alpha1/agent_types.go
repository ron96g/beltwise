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

// AgentModel is the model an agent declares: a tier, never a vendor or model name (AGENTS.md rule 17).
type AgentModel struct {
	// Tier is the model tier the agent requests (e.g. reasoning, coding, fast).
	Tier string `json:"tier"`
}

// AgentHumanCounterpart is the human role that validates an agent's output.
type AgentHumanCounterpart struct {
	// Role is the human role's name.
	Role string `json:"role"`
}

// AgentSpec is the Agent definition in full (ADR-0117 §1): the schema is the contract, so every field the authored
// definition declares is typed and an unknown field is rejected — there is no spec-level preserve-unknown-fields. The
// deferred v1 fields (permissions, invocation, delegates, toolServerRefs, chat, sandboxRef, retrospectiveFeedback) are
// added when they gain a consumer (AGENTS.md rule 13; ToolServer/KnowledgeSource are C3).
type AgentSpec struct {
	// Role is the agent's human-readable role.
	Role string `json:"role"`
	// Model is the model tier the agent requests (never a vendor or model name; AGENTS.md rule 17).
	// +optional
	Model *AgentModel `json:"model,omitempty"`
	// SkillRefs are the skills the agent may use. The run delivers them as OpenCode config; OpenCode advertises only
	// their description and loads their body just in time (ADR-0118 §3).
	// +optional
	SkillRefs []LocalRef `json:"skillRefs,omitempty"`
	// Tools are the tool names the agent may use (its declared tools, narrowed by the factory).
	// +optional
	Tools []string `json:"tools,omitempty"`
	// Mode is how the agent may run: `primary` (a stage agent, the default), `subagent` (launched by another agent) or
	// `all` (either). It maps to OpenCode's agent mode (ADR-0118 §6): a `subagent`/`all` agent is delivered to a run as
	// a launchable subagent, so a primary can delegate an exploratory step to a fresh child session.
	// +kubebuilder:validation:Enum=primary;subagent;all
	// +kubebuilder:default=primary
	// +optional
	Mode string `json:"mode,omitempty"`
	// MaxSteps is the agent's model-step budget (ADR-0118 §2): the run's budget when the step declares none. A
	// planner-shaped agent (research plus several schema-typed outputs) needs more than a short default, so it can
	// raise it here; a step's own MaxSteps overrides it, and the factory default applies when neither is set.
	// +kubebuilder:validation:Minimum=1
	// +optional
	MaxSteps *int32 `json:"maxSteps,omitempty"`
	// HumanCounterpart is the human role that validates the agent's output. It is a declared field with a deferred
	// consumer: M18's role-based gate approvers read it (AGENTS.md rule 13).
	// +optional
	HumanCounterpart *AgentHumanCounterpart `json:"humanCounterpart,omitempty"`
	// Prompt is the agent's system prompt: the authored Markdown body (ADR-0118 §2). The data plane materializes it as
	// `.opencode/agents/<name>.md`, so OpenCode loads it natively.
	Prompt string `json:"prompt"`
}

// +kubebuilder:object:root=true
// +kubebuilder:resource:scope=Namespaced
// +kubebuilder:printcolumn:name="Role",type=string,JSONPath=".spec.role"
// +kubebuilder:printcolumn:name="Tier",type=string,JSONPath=".spec.model.tier"

// Agent is a definition CRD: an AI persona that does work within a phase (ADR-0117 §1). It is a KRM resource applied
// from the repository's agents/*.md (frontmatter → spec, body → prompt); the control plane resolves it from the API
// server, never the filesystem (AGENTS.md rule 22), and the data plane materializes it as OpenCode config (ADR-0118 §1).
type Agent struct {
	metav1.TypeMeta `json:",inline"`

	// metadata is a standard object metadata
	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`

	// spec defines the desired state of Agent
	// +required
	Spec AgentSpec `json:"spec"`
}

// +kubebuilder:object:root=true

// AgentList contains a list of Agent
type AgentList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitzero"`
	Items           []Agent `json:"items"`
}

func init() {
	SchemeBuilder.Register(func(s *runtime.Scheme) error {
		s.AddKnownTypes(SchemeGroupVersion, &Agent{}, &AgentList{})
		return nil
	})
}
