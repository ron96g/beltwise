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

// WorkspacePhase is the lifecycle phase of a Workspace.
// +kubebuilder:validation:Enum=Pending;Preparing;Ready;Failed
type WorkspacePhase string

const (
	// WorkspacePending is a freshly created workspace that has not been prepared yet.
	WorkspacePending WorkspacePhase = "Pending"
	// WorkspacePreparing is a workspace whose code state is being materialized.
	WorkspacePreparing WorkspacePhase = "Preparing"
	// WorkspaceReady is a workspace whose code state is pinned and materialized on disk.
	WorkspaceReady WorkspacePhase = "Ready"
	// WorkspaceFailed is a terminal workspace whose preparation failed; the message explains why.
	WorkspaceFailed WorkspacePhase = "Failed"
)

// WorkspaceSpec defines the desired state of Workspace: the pinned code state of one repository for one work item.
// Written by the WorkItem engine (AGENTS.md rule 5).
type WorkspaceSpec struct {
	// WorkItemRef is the item whose code state this workspace pins.
	WorkItemRef LocalRef `json:"workItemRef"`
	// RepositoryRef is the repository this workspace materializes.
	RepositoryRef LocalRef `json:"repositoryRef"`
	// BaseRef is the git ref the workspace is based on; when empty the resolver's baseRef, then the repository's
	// default branch, then HEAD is used.
	// +optional
	// +kubebuilder:validation:Pattern=`^[^-\x00-\x20\x7f][^\x00-\x20\x7f]*$`
	// +kubebuilder:validation:MaxLength=255
	BaseRef string `json:"baseRef,omitempty"`
	// Branch is the factory branch the workspace belongs to; recorded for provenance.
	// +optional
	Branch string `json:"branch,omitempty"`
}

// WorkspaceStatus defines the observed state of Workspace. Written only by the Workspace controller (AGENTS.md rule 5).
type WorkspaceStatus struct {
	// phase of the workspace.
	// +optional
	Phase WorkspacePhase `json:"phase,omitempty"`
	// observedGeneration is the spec generation this status reflects.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
	// path is the factory-materialized, read-only directory the run's sandbox mounts.
	// +optional
	Path string `json:"path,omitempty"`
	// baseCommit is the commit the code state is pinned at; every run of the item starts from it.
	// +optional
	BaseCommit string `json:"baseCommit,omitempty"`
	// headCommit is the commit the materialized checkout is on (equal to baseCommit for a fresh pin).
	// +optional
	HeadCommit string `json:"headCommit,omitempty"`
	// message explains a non-Ready phase.
	// +optional
	Message string `json:"message,omitempty"`
	// conditions represent the current state of the Workspace resource.
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status

// Workspace is the per-item, per-repository pinned code state all agents of an item see (ADR-0021, ADR-0102).
type Workspace struct {
	metav1.TypeMeta `json:",inline"`

	// metadata is a standard object metadata
	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`

	// spec defines the desired state of Workspace
	// +required
	Spec WorkspaceSpec `json:"spec"`

	// status defines the observed state of Workspace
	// +optional
	Status WorkspaceStatus `json:"status,omitzero"`
}

// +kubebuilder:object:root=true

// WorkspaceList contains a list of Workspace
type WorkspaceList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitzero"`
	Items           []Workspace `json:"items"`
}

func init() {
	SchemeBuilder.Register(func(s *runtime.Scheme) error {
		s.AddKnownTypes(SchemeGroupVersion, &Workspace{}, &WorkspaceList{})
		return nil
	})
}
