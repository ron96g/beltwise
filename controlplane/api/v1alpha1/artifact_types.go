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

// ArtifactSupersededLabel marks an artifact that a newer artifact of the same (stage, type) has superseded (ADR-0113 §1).
// An artifact is immutable, so supersession is expressed by this label, never by mutating the artifact's body.
const ArtifactSupersededLabel = "factory.ai-dlc.io/superseded"

// RestartSupersededLabel marks a work item's child (AgentRun, Artifact, CheckRun, Approval, Clarification) that a
// restart superseded (ADR-0133); its value is the restart id. A superseded child is history: the engine, the gates and
// the inputs ignore it, and it is never deleted.
const RestartSupersededLabel = "factory.ai-dlc.io/restart-superseded"

// IsSuperseded reports whether a resource's labels mark it superseded, by a newer artifact (ADR-0113 §1) or by a
// restart (ADR-0133).
func IsSuperseded(labels map[string]string) bool {
	return labels[ArtifactSupersededLabel] == "true" || labels[RestartSupersededLabel] != ""
}

// ArtifactUnitLabel records the Unit an artifact's producing run implemented (empty for stage-level artifacts).
// Supersession is scoped by it, so a Unit's result supersedes only an older result of the same Unit (ADR-0114 §2).
const ArtifactUnitLabel = "factory.ai-dlc.io/unit"

// ArtifactBranchLabel records the fan-out branch an artifact's producing run belonged to (ADR-0170 §2). Supersession is
// scoped by it, so one branch's findings never supersede another branch's.
const ArtifactBranchLabel = "factory.ai-dlc.io/fan-out-branch"

// ArtifactFormat is how an artifact's content is meant to be read (the ArtifactType's format).
// +kubebuilder:validation:Enum=markdown;json;yaml;git-ref
type ArtifactFormat string

const (
	// ArtifactMarkdown is a prose artifact (a plan, a design, a review report).
	ArtifactMarkdown ArtifactFormat = "markdown"
	// ArtifactJSON is a structured artifact (a unit manifest, a test-result set).
	ArtifactJSON ArtifactFormat = "json"
	// ArtifactYAML is a structured artifact authored in YAML.
	ArtifactYAML ArtifactFormat = "yaml"
	// ArtifactGitRef is a reference to a branch/PR with implementation and tests.
	ArtifactGitRef ArtifactFormat = "git-ref"
)

// ArtifactSpec defines an artifact: a durable, immutable output of one workflow stage (ADR-0113 §1). The AgentRun
// controller and the `publish_artifact` tool write spec; the resource is never mutated after creation (a newer artifact
// of the same (stage, artifactTypeRef) supersedes an older one via the ArtifactSupersededLabel label).
type ArtifactSpec struct {
	// WorkItemRef is the item this artifact belongs to.
	WorkItemRef LocalRef `json:"workItemRef"`
	// Stage is the workflow stage/phase that produced the artifact.
	Stage string `json:"stage"`
	// ArtifactTypeRef references the ArtifactType (a LocalRef, like every other cross-resource link; ADR-0113 §1). The
	// type is the single source of truth for the artifact's format.
	ArtifactTypeRef LocalRef `json:"artifactTypeRef"`
	// Content is the artifact body. Bounded to 256 KiB; an oversize artifact is rejected (ADR-0113 §3).
	// +kubebuilder:validation:MaxLength=262144
	Content string `json:"content"`
	// ProducedBy references the AgentRun that produced the artifact, when a run did.
	// +optional
	ProducedBy *LocalRef `json:"producedBy,omitempty"`
}

// ArtifactStatus is the observed state of an Artifact. Written only by the controller (AGENTS.md rule 5).
type ArtifactStatus struct {
	// observedGeneration is the spec generation this status reflects.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
	// conditions represent the current state of the Artifact resource.
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:printcolumn:name="Stage",type=string,JSONPath=".spec.stage"
// +kubebuilder:printcolumn:name="Type",type=string,JSONPath=".spec.artifactTypeRef.name"

// Artifact is a runtime kind: the immutable output of one workflow stage, owned by its WorkItem (ADR-0113 §1).
type Artifact struct {
	metav1.TypeMeta `json:",inline"`

	// metadata is a standard object metadata
	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`

	// spec defines the desired state of Artifact
	// +required
	Spec ArtifactSpec `json:"spec"`

	// status defines the observed state of Artifact
	// +optional
	Status ArtifactStatus `json:"status,omitzero"`
}

// +kubebuilder:object:root=true

// ArtifactList contains a list of Artifact
type ArtifactList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitzero"`
	Items           []Artifact `json:"items"`
}

func init() {
	SchemeBuilder.Register(func(s *runtime.Scheme) error {
		s.AddKnownTypes(SchemeGroupVersion, &Artifact{}, &ArtifactList{})
		return nil
	})
}
