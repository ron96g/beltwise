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

// SkillSpec is the Skill definition in full (ADR-0117 §1): the schema is the contract, so every field the authored
// definition declares is typed and an unknown field is rejected — there is no spec-level preserve-unknown-fields.
type SkillSpec struct {
	// Description is the one-line description OpenCode advertises at every model step (progressive disclosure,
	// ADR-0118 §3).
	Description string `json:"description"`
	// Instructions is the skill's body: the authored Markdown body, loaded just in time when the model calls the
	// `skill` tool (ADR-0118 §3).
	Instructions string `json:"instructions"`
}

// +kubebuilder:object:root=true
// +kubebuilder:resource:scope=Namespaced
// +kubebuilder:printcolumn:name="Description",type=string,JSONPath=".spec.description"

// Skill is a definition CRD: a reusable procedure an agent can be given (ADR-0117 §1). It is a KRM resource applied
// from the repository's skills/*.md (frontmatter → spec, body → instructions); the control plane resolves it from the
// API server, never the filesystem (AGENTS.md rule 22), and the data plane materializes it as OpenCode config
// (ADR-0118 §1).
type Skill struct {
	metav1.TypeMeta `json:",inline"`

	// metadata is a standard object metadata
	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`

	// spec defines the desired state of Skill
	// +required
	Spec SkillSpec `json:"spec"`
}

// +kubebuilder:object:root=true

// SkillList contains a list of Skill
type SkillList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitzero"`
	Items           []Skill `json:"items"`
}

func init() {
	SchemeBuilder.Register(func(s *runtime.Scheme) error {
		s.AddKnownTypes(SchemeGroupVersion, &Skill{}, &SkillList{})
		return nil
	})
}
