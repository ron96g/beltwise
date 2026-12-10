package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// ApprovalPolicyMode is how a passing policy acts (ADR-0180 §3).
// +kubebuilder:validation:Enum=enforce;dry-run
type ApprovalPolicyMode string

const (
	// ApprovalPolicyEnforce approves the gate when every rule passes.
	ApprovalPolicyEnforce ApprovalPolicyMode = "enforce"
	// ApprovalPolicyDryRun only records that the policy would have approved; a human still decides.
	ApprovalPolicyDryRun ApprovalPolicyMode = "dry-run"
)

// ApprovalPolicySpec is an approval policy in full (ADR-0180 §1): fully typed, no preserved-unknown fields.
type ApprovalPolicySpec struct {
	// Mode is enforce (approve when every rule passes) or dry-run (record only).
	Mode ApprovalPolicyMode `json:"mode"`
	// Selector restricts the gates the policy may apply to; an empty list matches any value.
	// +optional
	Selector ApprovalPolicySelector `json:"selector,omitempty"`
	// Rules all must pass (AND); unknown or error fails the rule (fail closed).
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=16
	Rules []ApprovalPolicyRule `json:"rules"`
}

// ApprovalPolicySelector selects the gates a policy may apply to.
type ApprovalPolicySelector struct {
	// GateTypes are the gate types; empty matches every gate type (the admission policy warns).
	// +optional
	GateTypes []string `json:"gateTypes,omitempty"`
	// Workflows are the workflow names; empty matches any.
	// +optional
	Workflows []string `json:"workflows,omitempty"`
	// Stages are the stage names; empty matches any.
	// +optional
	Stages []string `json:"stages,omitempty"`
	// Repositories are the repository names; empty matches any. Every repository of the item must be listed.
	// +optional
	Repositories []string `json:"repositories,omitempty"`
}

// ApprovalPolicyRule is one rule: a registered signal and its typed parameters. Which parameters apply depends on the
// signal; the signal registry ignores the others.
type ApprovalPolicyRule struct {
	// Signal names a registered policy signal (changed-paths, diff-size, checks, review-verdict, verification-outcome,
	// open-decisions, manual-obligations, unit-count).
	// +kubebuilder:validation:Enum=changed-paths;diff-size;checks;review-verdict;verification-outcome;open-decisions;manual-obligations;unit-count
	Signal string `json:"signal"`
	// Allow: changed-paths — globs every changed path must match; review-verdict — the verdicts that may pass.
	// +optional
	Allow []string `json:"allow,omitempty"`
	// Deny: changed-paths — globs no changed path may match (deny wins over allow).
	// +optional
	Deny []string `json:"deny,omitempty"`
	// MaxLinesChanged: diff-size — the most added+deleted lines.
	// +kubebuilder:validation:Minimum=0
	// +optional
	MaxLinesChanged *int32 `json:"maxLinesChanged,omitempty"`
	// MaxFiles: diff-size — the most changed files.
	// +kubebuilder:validation:Minimum=0
	// +optional
	MaxFiles *int32 `json:"maxFiles,omitempty"`
	// Require: checks — the result every newest check of the candidate must have.
	// +kubebuilder:validation:Enum=passed
	// +optional
	Require string `json:"require,omitempty"`
	// MaxUnits: unit-count — the most Units the units-of-work manifest may declare.
	// +kubebuilder:validation:Minimum=0
	// +optional
	MaxUnits *int32 `json:"maxUnits,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:resource:scope=Namespaced
// +kubebuilder:printcolumn:name="Mode",type=string,JSONPath=".spec.mode"

// ApprovalPolicy is a definition CRD (ADR-0180): an explicit, reviewable policy that auto-approves a low-impact gate
// from the control plane's own deterministic signals. Resolved from the API server, never a file (rule 22).
type ApprovalPolicy struct {
	metav1.TypeMeta `json:",inline"`
	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`
	// +required
	Spec ApprovalPolicySpec `json:"spec"`
}

// +kubebuilder:object:root=true

// ApprovalPolicyList contains a list of ApprovalPolicy.
type ApprovalPolicyList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitzero"`
	Items           []ApprovalPolicy `json:"items"`
}

func init() {
	SchemeBuilder.Register(func(s *runtime.Scheme) error {
		s.AddKnownTypes(SchemeGroupVersion, &ApprovalPolicy{}, &ApprovalPolicyList{})
		return nil
	})
}
