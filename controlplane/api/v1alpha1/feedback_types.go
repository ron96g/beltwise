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

// FeedbackProducer identifies the run/agent/stage/step that produced the artifact a note annotates, so the note reaches
// the next run of that stage/step (ADR-0123 §1/§2). A note is about a version produced by a specific run, so the
// producer is recorded with the note rather than re-derived from the (possibly superseded) artifact.
type FeedbackProducer struct {
	// Run is the AgentRun that produced the annotated artifact.
	// +optional
	Run string `json:"run,omitempty"`
	// Agent is the agent that ran.
	// +optional
	Agent string `json:"agent,omitempty"`
	// Stage is the workflow stage the note is for.
	// +optional
	Stage string `json:"stage,omitempty"`
	// Step is the step within the stage (the stage name for a single-agent stage).
	// +optional
	Step string `json:"step,omitempty"`
}

// FeedbackSpec is one inline note a human left on an artifact version (ADR-0123 §1): the exact Artifact the human read,
// the passage they selected and their comment. It is owned by the item.
type FeedbackSpec struct {
	// WorkItemRef is the item the note belongs to.
	WorkItemRef LocalRef `json:"workItemRef"`
	// TargetRef references the exact Artifact the human read (an artifact is immutable, so a note is about a version).
	TargetRef LocalRef `json:"targetRef"`
	// ProducedBy identifies the run/agent/stage/step that produced the artifact, so the note reaches the next run of
	// that stage/step (ADR-0123 §2).
	ProducedBy FeedbackProducer `json:"producedBy"`
	// Quote is the passage the human selected.
	// +optional
	Quote string `json:"quote,omitempty"`
	// Comment is the note. Bounded to 8 KiB; a larger note is rejected.
	// +kubebuilder:validation:MaxLength=8192
	Comment string `json:"comment"`
	// Author records who wrote the note (a name or a role).
	// +optional
	Author string `json:"author,omitempty"`
	// Submitted marks the note as submitted by the human; a draft is not yet delivered to a run (ADR-0123 §1).
	// +optional
	Submitted bool `json:"submitted,omitempty"`
	// Batch is the id of the submission that submitted the note together with the item's other drafts (ADR-0140 §2).
	// +optional
	Batch string `json:"batch,omitempty"`
	// SubmittedBy records who submitted the batch.
	// +optional
	SubmittedBy string `json:"submittedBy,omitempty"`
}

// FeedbackStatus is the observed state of a Feedback. Written only by the controller (AGENTS.md rule 5).
type FeedbackStatus struct {
	// observedGeneration is the spec generation this status reflects.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
	// conditions represent the current state of the Feedback resource.
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:printcolumn:name="Target",type=string,JSONPath=".spec.targetRef.name"
// +kubebuilder:printcolumn:name="Stage",type=string,JSONPath=".spec.producedBy.stage"
// +kubebuilder:printcolumn:name="Submitted",type=boolean,JSONPath=".spec.submitted"

// Feedback is a runtime kind: an inline note on an artifact version, owned by its WorkItem (ADR-0123 §1). It is
// delivered to the next run of the producing stage/step as an input file, never as a shared prompt (ADR-0123 §2).
type Feedback struct {
	metav1.TypeMeta `json:",inline"`

	// metadata is a standard object metadata
	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`

	// spec defines the desired state of Feedback
	// +required
	Spec FeedbackSpec `json:"spec"`

	// status defines the observed state of Feedback
	// +optional
	Status FeedbackStatus `json:"status,omitzero"`
}

// +kubebuilder:object:root=true

// FeedbackList contains a list of Feedback
type FeedbackList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitzero"`
	Items           []Feedback `json:"items"`
}

func init() {
	SchemeBuilder.Register(func(s *runtime.Scheme) error {
		s.AddKnownTypes(SchemeGroupVersion, &Feedback{}, &FeedbackList{})
		return nil
	})
}
