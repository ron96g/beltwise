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

// ClarificationSpec is a durable question a run asked. Humans write the answers; the controller reads them.
type ClarificationSpec struct {
	// WorkItemRef is the blocked item.
	WorkItemRef LocalRef `json:"workItemRef"`
	// Stage is the stage that asked.
	Stage string `json:"stage"`
	// Questions are the questions a human must answer.
	Questions []string `json:"questions"`
	// Answers are written by a human, one per question.
	// +optional
	Answers []string `json:"answers,omitempty"`
	// AnsweredBy records who answered.
	// +optional
	AnsweredBy string `json:"answeredBy,omitempty"`
	// Decisions are a plan's decision-sheet questions, carried structurally when the clarification asks a human to
	// decide a plan (ADR-0139 §1); Questions then holds their question texts in the same order.
	// +optional
	Decisions []DecisionQuestion `json:"decisions,omitempty"`
	// DecisionAnswers are written by a human, one per decision answered (ADR-0139 §1).
	// +optional
	DecisionAnswers []DecisionAnswer `json:"decisionAnswers,omitempty"`
}

// DecisionQuestion is one decision of a plan's decision sheet (the implementation-plan's `decisions[]`).
type DecisionQuestion struct {
	ID       string   `json:"id"`
	Question string   `json:"question"`
	Options  []string `json:"options"`
	// +optional
	Recommendation string `json:"recommendation,omitempty"`
	// +optional
	Rationale string `json:"rationale,omitempty"`
	// +optional
	Required bool `json:"required,omitempty"`
}

// DecisionAnswer is a human's answer to one decision: one of its options, or "other" with a note.
type DecisionAnswer struct {
	DecisionID string `json:"decisionId"`
	// Choice is one of the decision's options, or "other" (the note then says what).
	// +optional
	Choice string `json:"choice,omitempty"`
	// +optional
	Note string `json:"note,omitempty"`
}

// ClarificationStatus is written only by the controller.
type ClarificationStatus struct {
	// Phase is Open or Answered.
	// +optional
	// +kubebuilder:validation:Enum=Open;Answered
	Phase string `json:"phase,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status

// Clarification is a pending question that blocks an item.
type Clarification struct {
	metav1.TypeMeta `json:",inline"`

	// metadata is a standard object metadata
	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`

	// spec defines the desired state of Clarification
	// +required
	Spec ClarificationSpec `json:"spec"`

	// status defines the observed state of Clarification
	// +optional
	Status ClarificationStatus `json:"status,omitzero"`
}

// +kubebuilder:object:root=true

// ClarificationList contains a list of Clarification
type ClarificationList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitzero"`
	Items           []Clarification `json:"items"`
}

func init() {
	SchemeBuilder.Register(func(s *runtime.Scheme) error {
		s.AddKnownTypes(SchemeGroupVersion, &Clarification{}, &ClarificationList{})
		return nil
	})
}
