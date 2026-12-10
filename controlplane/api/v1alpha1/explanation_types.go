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

// ExplanationPhase is where an explain answer is.
// +kubebuilder:validation:Enum=Answering;Answered;Failed
type ExplanationPhase string

const (
	ExplanationAnswering ExplanationPhase = "Answering"
	ExplanationAnswered  ExplanationPhase = "Answered"
	ExplanationFailed    ExplanationPhase = "Failed"
)

// ExplanationSpec is a question a human asked an agent about one of its runs (ADR-0144 §3). Written once by the asking
// side (the console's UI listener).
type ExplanationSpec struct {
	// WorkItemRef is the item the explained run belongs to.
	WorkItemRef LocalRef `json:"workItemRef"`
	// RunRef is the AgentRun whose work is explained.
	RunRef LocalRef `json:"runRef"`
	// AgentRef is the agent that did the work and answers in its own voice.
	AgentRef LocalRef `json:"agentRef"`
	// Quote is the passage the question is about, when asked from a selection.
	// +kubebuilder:validation:MaxLength=4096
	// +optional
	Quote string `json:"quote,omitempty"`
	// Question is what the human asked.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=4096
	Question string `json:"question"`
	// AskedBy is the asking principal (ADR-0135 §4).
	// +optional
	AskedBy string `json:"askedBy,omitempty"`
	// Via is where the question was asked.
	// +kubebuilder:validation:Enum=popover;rivet
	Via string `json:"via"`
	// Thread names the previous Explanation of the conversation, so a follow-up carries its context.
	// +optional
	Thread string `json:"thread,omitempty"`
}

// ExplanationStatus is the answer, written once by the explaining side through the UI listener's answer route.
type ExplanationStatus struct {
	// +optional
	Phase ExplanationPhase `json:"phase,omitempty"`
	// Answer is the agent's explanation (bounded).
	// +kubebuilder:validation:MaxLength=65536
	// +optional
	Answer string `json:"answer,omitempty"`
	// Model is the model (tier) that answered.
	// +optional
	Model string `json:"model,omitempty"`
	// Message is why answering failed.
	// +optional
	Message string `json:"message,omitempty"`
	// AnsweredAt is when the answer was recorded.
	// +optional
	AnsweredAt *metav1.Time `json:"answeredAt,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:printcolumn:name="Run",type=string,JSONPath=".spec.runRef.name"
// +kubebuilder:printcolumn:name="Agent",type=string,JSONPath=".spec.agentRef.name"
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=".status.phase"

// Explanation is a runtime kind: a read-only question to an agent about its earlier run and the agent's answer,
// owned by the WorkItem (ADR-0144 §3). It never feeds a run's inputs and never moves an item.
type Explanation struct {
	metav1.TypeMeta `json:",inline"`
	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`
	// +required
	Spec ExplanationSpec `json:"spec"`
	// +optional
	Status ExplanationStatus `json:"status,omitzero"`
}

// +kubebuilder:object:root=true

// ExplanationList contains a list of Explanation.
type ExplanationList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitzero"`
	Items           []Explanation `json:"items"`
}

func init() {
	SchemeBuilder.Register(func(s *runtime.Scheme) error {
		s.AddKnownTypes(SchemeGroupVersion, &Explanation{}, &ExplanationList{})
		return nil
	})
}
