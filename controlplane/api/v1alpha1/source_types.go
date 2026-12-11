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

// SourceSpec is the Source definition in full (ADR-0115 §3): the schema is the contract, so every field the authored
// definition declares is typed and an unknown field is rejected — there is no spec-level preserve-unknown-fields.
// Only the genuinely per-connector sub-objects stay open (`connection`, `sync.filter`, `writeBack.issues.fields`).
// +kubebuilder:validation:XValidation:rule="!has(self.sync) || !has(self.sync.mode) || self.sync.mode != 'poll' || has(self.sync.pollInterval)",message="poll mode needs sync.pollInterval"
type SourceSpec struct {
	// Type selects the connector (the registry key).
	Type string `json:"type"`
	// Connection is where the source's items live and how to authenticate. Its settings differ per connector, so
	// unknown fields are preserved (ADR-0115 §3); the common fields are typed.
	// +optional
	// +kubebuilder:pruning:PreserveUnknownFields
	Connection *SourceConnection `json:"connection,omitempty"`
	// Sync is how the source is kept in step with the factory.
	// +optional
	Sync *SourceSync `json:"sync,omitempty"`
	// Mapping maps an item's fields to the WorkItem's (e.g. title → fields.summary).
	// +optional
	Mapping map[string]string `json:"mapping,omitempty"`
	// Defaults are the resources a synced item inherits.
	// +optional
	Defaults *SourceDefaults `json:"defaults,omitempty"`
	// WriteBack are the explicit human-reviewed actions a source permits.
	// +optional
	WriteBack *SourceWriteBack `json:"writeBack,omitempty"`
}

// SourceConnection is where a source's items live and how to authenticate. The settings differ per registered
// connector, so the field is preserved-open (ADR-0115 §3); the common fields are typed.
// +kubebuilder:validation:XValidation:rule="!(has(self.secretRef) && has(self.auth))",message="secretRef and auth are mutually exclusive"
type SourceConnection struct {
	// URL is the API base URL (e.g. a Jira instance).
	// +optional
	URL string `json:"url,omitempty"`
	// Repo is the repository a GitHub source reads (`owner/name`).
	// +optional
	Repo string `json:"repo,omitempty"`
	// SecretRef selects the Secret key holding the connector's token.
	// +optional
	SecretRef *SecretKeySelector `json:"secretRef,omitempty"`
	// Auth is a minted credential (a GitHub App), exclusive with secretRef (ADR-0222).
	// +optional
	Auth *ForgeAuth `json:"auth,omitempty"`
	// Deployment is the deployment shape of a hosted connector (e.g. Jira cloud vs datacenter).
	// +optional
	Deployment string `json:"deployment,omitempty"`
}

// SourceSync is how a source is kept in step with the factory.
type SourceSync struct {
	// Mode is poll or webhook.
	// +optional
	// +kubebuilder:validation:Enum=webhook;poll
	Mode string `json:"mode,omitempty"`
	// PollInterval is how often a poll source is synced.
	// +optional
	PollInterval string `json:"pollInterval,omitempty"`
	// Filter narrows the items a source fetches. Its settings differ per connector, so unknown fields are preserved
	// (ADR-0115 §3); the common fields are typed.
	// +optional
	// +kubebuilder:pruning:PreserveUnknownFields
	Filter *SourceFilter `json:"filter,omitempty"`
	// Bidirectional permits the factory to write back (comment on) the source's items.
	// +optional
	Bidirectional bool `json:"bidirectional,omitempty"`
}

// SourceFilter narrows the items a source fetches. The settings differ per registered connector, so the field is
// preserved-open (ADR-0115 §3); the common fields are typed.
type SourceFilter struct {
	// Labels selects items carrying one of these labels.
	// +optional
	Labels []string `json:"labels,omitempty"`
	// JQL is a Jira query selecting the items to import.
	// +optional
	JQL string `json:"jql,omitempty"`
}

// SourceDefaults are the factory resources a synced item inherits.
type SourceDefaults struct {
	// WorkflowRef names the Workflow that drives a synced item.
	// +optional
	WorkflowRef *LocalRef `json:"workflowRef,omitempty"`
	// RepositoryRefs name the repositories a synced item works on.
	// +optional
	RepositoryRefs []LocalRef `json:"repositoryRefs,omitempty"`
}

// SourceWriteBack are the explicit human-reviewed actions a source permits, independent of automatic clarification
// synchronization.
type SourceWriteBack struct {
	// ReplyVisibilities are the visibilities a reply may be posted with.
	// +optional
	// +kubebuilder:validation:items:Enum=public;internal
	ReplyVisibilities []string `json:"replyVisibilities,omitempty"`
	// Transitions permits live tracker transitions, confirmed by a human.
	// +optional
	Transitions bool `json:"transitions,omitempty"`
	// Issues permits creating issues in the tracker (ADR-0066).
	// +optional
	Issues *SourceWriteBackIssues `json:"issues,omitempty"`
	// PullRequestReviews are the review actions the factory may post (ADR-0094).
	// +optional
	// +kubebuilder:validation:items:Enum=comment;approve;request-changes
	PullRequestReviews []string `json:"pullRequestReviews,omitempty"`
}

// SourceWriteBackIssues permits creating issues in the tracker (ADR-0066).
type SourceWriteBackIssues struct {
	// Project is the tracker project new issues are created in.
	// +optional
	Project string `json:"project,omitempty"`
	// LinkOrigin links a created follow-up ticket to its origin ticket (ADR-0068).
	// +optional
	LinkOrigin bool `json:"linkOrigin,omitempty"`
	// IssueType is the tracker issue type new issues are created with.
	// +optional
	IssueType string `json:"issueType,omitempty"`
	// Fields are the tracker-specific issue fields (an arbitrary JSON object), preserved verbatim.
	// +optional
	// +kubebuilder:pruning:PreserveUnknownFields
	Fields runtime.RawExtension `json:"fields,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:resource:scope=Namespaced
// +kubebuilder:printcolumn:name="Type",type=string,JSONPath=".spec.type"
// +kubebuilder:printcolumn:name="Mode",type=string,JSONPath=".spec.sync.mode"

// Source is a definition CRD: how the factory imports work from an external system and writes back to it
// (ADR-0115 §1). It is a KRM resource applied from the repository's sources/*.yaml; the control plane resolves it from
// the API server, never the filesystem (AGENTS.md rule 22).
type Source struct {
	metav1.TypeMeta `json:",inline"`

	// metadata is a standard object metadata
	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`

	// spec defines the desired state of Source
	// +required
	Spec SourceSpec `json:"spec"`
}

// +kubebuilder:object:root=true

// SourceList contains a list of Source
type SourceList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitzero"`
	Items           []Source `json:"items"`
}

func init() {
	SchemeBuilder.Register(func(s *runtime.Scheme) error {
		s.AddKnownTypes(SchemeGroupVersion, &Source{}, &SourceList{})
		return nil
	})
}
