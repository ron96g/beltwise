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

// DiscussionPhase is where a discussion's warm session is (ADR-0191 §2).
// +kubebuilder:validation:Enum=Warming;Ready;Idle;Failed
type DiscussionPhase string

const (
	DiscussionWarming DiscussionPhase = "Warming"
	DiscussionReady   DiscussionPhase = "Ready"
	DiscussionIdle    DiscussionPhase = "Idle"
	DiscussionFailed  DiscussionPhase = "Failed"
)

// DiscussionDecision is a human's decision on a finding the discussion agent proposed (ADR-0191 §5).
type DiscussionDecision struct {
	// Proposal is the proposal id the tool surface returned.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=64
	Proposal string `json:"proposal"`
	// Action is what the human decided.
	// +kubebuilder:validation:Enum=confirmed;discarded
	Action string `json:"action"`
	// By is the deciding principal.
	// +optional
	By string `json:"by,omitempty"`
	// Artifact is the review report version the confirmed finding was appended to.
	// +optional
	Artifact string `json:"artifact,omitempty"`
	// At is when the decision was recorded.
	// +optional
	At *metav1.Time `json:"at,omitempty"`
}

// DiscussionSpec is an item's discussion with a live agent (ADR-0191 §2). Written by the UI listener.
type DiscussionSpec struct {
	// WorkItemRef is the item discussed.
	WorkItemRef LocalRef `json:"workItemRef"`
	// AgentRef is the agent that answers.
	AgentRef LocalRef `json:"agentRef"`
	// Repository is the item's repository the session reads; empty when the item has none.
	// +optional
	Repository string `json:"repository,omitempty"`
	// Commit is the code state the session reads: the item's candidate, else its pinned revision.
	// +optional
	Commit string `json:"commit,omitempty"`
	// OpenedBy is the principal who opened the discussion (ADR-0135 §4).
	// +optional
	OpenedBy string `json:"openedBy,omitempty"`
	// Decisions are the human's decisions on proposed findings, at most one per proposal.
	// +kubebuilder:validation:MaxItems=200
	// +listType=atomic
	// +optional
	Decisions []DiscussionDecision `json:"decisions,omitempty"`
}

// DiscussionStatus is the warm session's state, written only by the Discussion controller.
type DiscussionStatus struct {
	// +optional
	Phase DiscussionPhase `json:"phase,omitempty"`
	// StartedAt is when the current session started.
	// +optional
	StartedAt *metav1.Time `json:"startedAt,omitempty"`
	// LastTurnAt is when the last turn was sent.
	// +optional
	LastTurnAt *metav1.Time `json:"lastTurnAt,omitempty"`
	// Turns counts the turns sent to the current session.
	// +optional
	Turns int32 `json:"turns,omitempty"`
	// Message says why the session failed or went idle.
	// +optional
	Message string `json:"message,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:printcolumn:name="Item",type=string,JSONPath=".spec.workItemRef.name"
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=".status.phase"
// +kubebuilder:printcolumn:name="Commit",type=string,JSONPath=".spec.commit"

// Discussion is a runtime kind: a human's conversation with a live, read-only agent about a work item, owned by the
// WorkItem (ADR-0191). It never moves the item; a proposed finding reaches the review only through a human's confirm.
type Discussion struct {
	metav1.TypeMeta `json:",inline"`
	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`
	// +required
	Spec DiscussionSpec `json:"spec"`
	// +optional
	Status DiscussionStatus `json:"status,omitzero"`
}

// +kubebuilder:object:root=true

// DiscussionList contains a list of Discussion.
type DiscussionList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitzero"`
	Items           []Discussion `json:"items"`
}

func init() {
	SchemeBuilder.Register(func(s *runtime.Scheme) error {
		s.AddKnownTypes(SchemeGroupVersion, &Discussion{}, &DiscussionList{})
		return nil
	})
}
