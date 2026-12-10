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

// ArtifactTypeSpec defines a typed artifact: its format and an optional JSON Schema its content must conform to
// (ADR-0113 §2).
type ArtifactTypeSpec struct {
	// Format is the artifact's format.
	// +kubebuilder:validation:Enum=markdown;json;yaml;git-ref
	Format string `json:"format"`
	// Collection reports whether the artifact is a collection of items (e.g. a Unit manifest).
	// +optional
	Collection bool `json:"collection,omitempty"`
	// Description is the type's human-readable purpose.
	// +optional
	Description string `json:"description,omitempty"`
	// Schema is the optional JSON Schema (draft 2020-12) an artifact's content must conform to.
	// +optional
	Schema *ArtifactTypeSchema `json:"schema,omitempty"`
	// Markdown is the content contract of a markdown type (ADR-0146): the diagrams and sections it must contain, checked
	// by `publish_artifact` (a missing or invalid one is a structured repair error).
	// +optional
	Markdown *MarkdownContract `json:"markdown,omitempty"`
	// Export says which exports include artifacts of this type (ADR-0177); absent means none.
	// +optional
	Export *ArtifactExport `json:"export,omitempty"`
}

// ArtifactExport marks a type for the factory's exports (ADR-0177).
type ArtifactExport struct {
	// Design includes the type's live artifacts in a work item's design export.
	// +optional
	Design bool `json:"design,omitempty"`
}

// MarkdownContract is what a markdown artifact must contain (ADR-0146).
type MarkdownContract struct {
	// Diagrams are the Mermaid diagrams the artifact must contain, one per requirement, each of one of its types.
	// +optional
	// +kubebuilder:validation:MaxItems=8
	Diagrams []DiagramRequirement `json:"diagrams,omitempty"`
	// RequiredSections are headings (any level, case-insensitive) the artifact must contain.
	// +optional
	// +kubebuilder:validation:MaxItems=16
	RequiredSections []string `json:"requiredSections,omitempty"`
}

// DiagramRequirement is one required Mermaid diagram: what it shows and which diagram types satisfy it.
type DiagramRequirement struct {
	// Purpose says what the diagram shows (named in the repair error).
	// +kubebuilder:validation:MinLength=1
	Purpose string `json:"purpose"`
	// Types are the Mermaid diagram types that satisfy it (any of).
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:items:Enum=classDiagram;erDiagram;sequenceDiagram;flowchart;graph;stateDiagram;stateDiagram-v2;C4Context;C4Container;C4Component
	Types []string `json:"types"`
}

// ArtifactTypeSchema is an ArtifactType's versioned JSON Schema contract.
type ArtifactTypeSchema struct {
	// Version is the schema's version string.
	Version string `json:"version"`
	// JSONSchema is the JSON Schema document (draft 2020-12), kept verbatim as a free-form object.
	// +kubebuilder:pruning:PreserveUnknownFields
	JSONSchema runtime.RawExtension `json:"jsonSchema"`
}

// +kubebuilder:object:root=true
// +kubebuilder:resource:scope=Namespaced

// ArtifactType is a definition: a typed artifact's format and JSON Schema contract (ADR-0113 §2). It is a KRM resource
// applied from the repository's artifacts/*.yaml; the control plane resolves it from the API server, never the
// filesystem (AGENTS.md rule 22).
type ArtifactType struct {
	metav1.TypeMeta `json:",inline"`

	// metadata is a standard object metadata
	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`

	// spec defines the desired state of ArtifactType
	// +required
	Spec ArtifactTypeSpec `json:"spec"`
}

// +kubebuilder:object:root=true

// ArtifactTypeList contains a list of ArtifactType
type ArtifactTypeList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitzero"`
	Items           []ArtifactType `json:"items"`
}

func init() {
	SchemeBuilder.Register(func(s *runtime.Scheme) error {
		s.AddKnownTypes(SchemeGroupVersion, &ArtifactType{}, &ArtifactTypeList{})
		return nil
	})
}
