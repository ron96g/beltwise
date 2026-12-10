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

// +kubebuilder:validation:XValidation:rule="has(oldSelf.gateType) == has(self.gateType) && has(oldSelf.workflow) == has(self.workflow) && has(oldSelf.repositories) == has(self.repositories) && has(oldSelf.commit) == has(self.commit) && has(oldSelf.policyRefs) == has(self.policyRefs)",message="the gate context is frozen at creation"
// ApprovalSpec is a durable human decision at a gate. Humans write the decision; the controller reads it.
type ApprovalSpec struct {
	// WorkItemRef is the item awaiting the decision.
	WorkItemRef LocalRef `json:"workItemRef"`
	// Stage is the stage that created the approval.
	Stage string `json:"stage"`
	// Unit is deprecated and ignored (ADR-0153 removed the per-Unit review of ADR-0147 §4); an Approval that sets it is
	// superseded by the engine. Kept only so stored objects still decode.
	// +optional
	Unit string `json:"unit,omitempty"`
	// Approvers are the roles that may decide.
	// +optional
	Approvers []string `json:"approvers,omitempty"`
	// Criteria are the review criteria shown to the approver, copied from the gate that created this approval
	// (ADR-0117 §5).
	// +optional
	Criteria []string `json:"criteria,omitempty"`
	// Decision is written by a human, or by the Approval controller when an enforcing approval policy approves
	// (decidedBy `policy:<name>`; the one rule-5 exception, ADR-0180 §3). A policy never rejects.
	// +optional
	// +kubebuilder:validation:Enum=approve;reject
	Decision string `json:"decision,omitempty"`
	// DecidedBy records who decided: a human principal, or `policy:<name>`.
	// +optional
	DecidedBy string `json:"decidedBy,omitempty"`
	// Comment is the human's reason. A rejection carries one; it is delivered to the next runs of the item until the
	// gate is decided again (ADR-0135 §3).
	// +optional
	Comment string `json:"comment,omitempty"`
	// CheckedCriteria are the criteria the human ticked when deciding (a record, not enforced; ADR-0135 §2).
	// +optional
	CheckedCriteria []string `json:"checkedCriteria,omitempty"`
	// GateType is the type of the gate that created this approval (engine-written; ADR-0180).
	// +optional
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="the gate context is frozen at creation"
	GateType string `json:"gateType,omitempty"`
	// Workflow is the item's workflow at creation (engine-written; an approval policy's selector reads it).
	// +optional
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="the gate context is frozen at creation"
	Workflow string `json:"workflow,omitempty"`
	// Repositories are the item's repositories at creation (engine-written).
	// +optional
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="the gate context is frozen at creation"
	Repositories []string `json:"repositories,omitempty"`
	// Commit is the item's candidate commit when the approval was created; policies are evaluated against it.
	// +optional
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="the gate context is frozen at creation"
	Commit string `json:"commit,omitempty"`
	// PolicyRefs are the effective approval policies: the gate's policyRefs narrowed by the repositories'
	// approvalPolicyRefs (engine-written at creation; ADR-0180 §1). Empty: a human decides.
	// +optional
	// +kubebuilder:validation:XValidation:rule="self == oldSelf",message="the gate context is frozen at creation"
	PolicyRefs []string `json:"policyRefs,omitempty"`
}

// Approval phases (ApprovalStatus.Phase).
const (
	ApprovalPending    = "Pending"
	ApprovalApproved   = "Approved"
	ApprovalRejected   = "Rejected"
	ApprovalSuperseded = "Superseded"
	// ApprovalDecisionApprove is the approving ApprovalSpec.Decision.
	ApprovalDecisionApprove = "approve"
)

// ApprovalStatus is written only by the controller.
type ApprovalStatus struct {
	// Phase is Pending, Approved, Rejected, or Superseded (a restart superseded the open approval, ADR-0133).
	// +optional
	// +kubebuilder:validation:Enum=Pending;Approved;Rejected;Superseded
	Phase string `json:"phase,omitempty"`
	// PolicyEvaluated records that the approval's policies were evaluated (once per Approval, ADR-0180 §3).
	// +optional
	PolicyEvaluated bool `json:"policyEvaluated,omitempty"`
	// PolicyWaiting says why the policies are not evaluated yet (a check of the candidate still to finish).
	// +optional
	PolicyWaiting string `json:"policyWaiting,omitempty"`
	// Policy is the policy that approved the gate (enforce) or would have (dry-run).
	// +optional
	Policy *ApprovalPolicyResult `json:"policy,omitempty"`
	// Policies are every evaluated policy's result, in name order, with their failing reasons.
	// +optional
	Policies []ApprovalPolicyResult `json:"policies,omitempty"`
}

// ApprovalPolicyResult is one approval policy's evaluation on an Approval.
type ApprovalPolicyResult struct {
	// Name is the ApprovalPolicy.
	Name string `json:"name"`
	// Generation is the policy's metadata.generation evaluated.
	// +optional
	Generation int64 `json:"generation,omitempty"`
	// Mode is the policy's mode (enforce, dry-run); empty when the policy could not be resolved or does not apply.
	// +optional
	Mode string `json:"mode,omitempty"`
	// Passed reports that every rule passed.
	Passed bool `json:"passed"`
	// WouldApprove is a dry-run policy whose rules all passed.
	// +optional
	WouldApprove bool `json:"wouldApprove,omitempty"`
	// Reason is the first failing reason (empty when it passed).
	// +optional
	Reason string `json:"reason,omitempty"`
	// Signals are the rules' results in order.
	// +optional
	Signals []ApprovalSignalResult `json:"signals,omitempty"`
}

// ApprovalSignalResult is one rule's signal result.
type ApprovalSignalResult struct {
	// Name is the signal.
	Name string `json:"name"`
	// Result is pass, fail or unknown (unknown counts as fail).
	// +kubebuilder:validation:Enum=pass;fail;unknown
	Result string `json:"result"`
	// Reason explains a fail or unknown, or what passed.
	// +optional
	Reason string `json:"reason,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status

// Approval is a pending human decision at a gate.
type Approval struct {
	metav1.TypeMeta `json:",inline"`

	// metadata is a standard object metadata
	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`

	// spec defines the desired state of Approval
	// +required
	Spec ApprovalSpec `json:"spec"`

	// status defines the observed state of Approval
	// +optional
	Status ApprovalStatus `json:"status,omitzero"`
}

// +kubebuilder:object:root=true

// ApprovalList contains a list of Approval
type ApprovalList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitzero"`
	Items           []Approval `json:"items"`
}

func init() {
	SchemeBuilder.Register(func(s *runtime.Scheme) error {
		s.AddKnownTypes(SchemeGroupVersion, &Approval{}, &ApprovalList{})
		return nil
	})
}
