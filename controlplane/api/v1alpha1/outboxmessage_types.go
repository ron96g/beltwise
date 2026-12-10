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

// OutboxPhase is the delivery lifecycle phase of an OutboxMessage.
// +kubebuilder:validation:Enum=Pending;Delivering;Delivered;Failed
type OutboxPhase string

const (
	// OutboxPending is a message that has not been delivered yet (or that failed and will be retried).
	OutboxPending OutboxPhase = "Pending"
	// OutboxDelivering is a message whose handler is currently running.
	OutboxDelivering OutboxPhase = "Delivering"
	// OutboxDelivered is a terminal message whose handler succeeded.
	OutboxDelivered OutboxPhase = "Delivered"
	// OutboxFailed is a terminal message that exhausted its attempts, or that cannot be delivered at all.
	OutboxFailed OutboxPhase = "Failed"
)

// OutboxMessageSpec defines the desired state of OutboxMessage: one outbound effect to deliver through a handler.
// It is written by the reconciler that wants the effect — never by the outbox controller (AGENTS.md rule 5/rule 7).
type OutboxMessageSpec struct {
	// sourceRef names the Source the effect targets, when the effect reaches an external system.
	// +optional
	SourceRef *LocalRef `json:"sourceRef,omitempty"`
	// externalId is the external item the effect targets (e.g. a GitHub issue number).
	// +optional
	ExternalID string `json:"externalId,omitempty"`
	// action names the registered handler that delivers this message (the registry key).
	Action string `json:"action"`
	// payload is the handler-specific request body. Its shape is defined by the handler, not by the schema.
	// +optional
	Payload runtime.RawExtension `json:"payload,omitempty"`
}

// OutboxMessageStatus defines the observed state of OutboxMessage. Written only by the OutboxMessage controller
// (AGENTS.md rule 5), through the status subresource.
type OutboxMessageStatus struct {
	// phase of the delivery.
	// +optional
	Phase OutboxPhase `json:"phase,omitempty"`
	// observedGeneration is the spec generation this status reflects.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
	// attempts is how many times delivery has been attempted.
	// +optional
	Attempts int32 `json:"attempts,omitempty"`
	// lastError records why the last attempt failed (redacted).
	// +optional
	LastError string `json:"lastError,omitempty"`
	// nextAttemptAt is when the next delivery attempt is due (exponential backoff).
	// +optional
	NextAttemptAt *metav1.Time `json:"nextAttemptAt,omitempty"`
	// result is what the handler returned on success.
	// +optional
	Result *runtime.RawExtension `json:"result,omitempty"`
	// message explains the current phase.
	// +optional
	Message string `json:"message,omitempty"`
	// conditions represent the current state of the OutboxMessage resource.
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status

// OutboxMessage is a durable, retryable outbound effect delivered through a handler registry (ADR-0104). Its name is
// the idempotency key, so enqueuing the same message twice is a no-op.
type OutboxMessage struct {
	metav1.TypeMeta `json:",inline"`

	// metadata is a standard object metadata
	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`

	// spec defines the desired state of OutboxMessage
	// +required
	Spec OutboxMessageSpec `json:"spec"`

	// status defines the observed state of OutboxMessage
	// +optional
	Status OutboxMessageStatus `json:"status,omitzero"`
}

// +kubebuilder:object:root=true

// OutboxMessageList contains a list of OutboxMessage
type OutboxMessageList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitzero"`
	Items           []OutboxMessage `json:"items"`
}

func init() {
	SchemeBuilder.Register(func(s *runtime.Scheme) error {
		s.AddKnownTypes(SchemeGroupVersion, &OutboxMessage{}, &OutboxMessageList{})
		return nil
	})
}
