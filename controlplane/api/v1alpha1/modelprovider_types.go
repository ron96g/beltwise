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
	"encoding/json"
	"fmt"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// ModelProviderSpec is the ModelProvider definition in full (ADR-0116 §1): the schema is the contract, so every field
// the authored definition declares is typed and an unknown field is rejected — there is no spec-level
// preserve-unknown-fields. A provider maps model tiers (and, optionally, individual agents) to a vendor's models.
type ModelProviderSpec struct {
	// Type is the provider's protocol (e.g. openai-compatible, anthropic).
	Type string `json:"type"`
	// BaseURL is the provider's API base URL.
	// +optional
	BaseURL string `json:"baseUrl,omitempty"`
	// SecretRef selects the Secret key holding the provider key. Only the reference appears in a resource (rule 16).
	// +optional
	SecretRef *SecretKeySelector `json:"secretRef,omitempty"`
	// Models maps a model tier (reasoning, coding, fast) to a concrete model, or to a list of candidates tagged with
	// their model family (ADR-0181 §1). A provider must map at least one tier.
	// +kubebuilder:validation:MinProperties=1
	Models map[string]TierModels `json:"models"`
	// AgentModels maps an agent name to a concrete model, overriding the agent's tier for that agent only (ADR-0028).
	// +optional
	AgentModels map[string]string `json:"agentModels,omitempty"`
	// Default marks the preferred provider when several secrets resolve (ADR-0014).
	// +optional
	Default bool `json:"default,omitempty"`
	// Catalog names the registered model catalog that lists which APIs each of the provider's models supports
	// (ADR-0189 §1, e.g. github-copilot); absent means no catalog, so every candidate is kept.
	// +optional
	// +kubebuilder:validation:MinLength=1
	Catalog string `json:"catalog,omitempty"`
}

// ModelCandidate is one model a tier may resolve to, tagged with its model family (ADR-0181 §1). The family is an
// operator-chosen label (anthropic, openai, google, …) grouping models of one training lineage: the unit of diversity.
type ModelCandidate struct {
	// Model is the provider's concrete model name.
	// +kubebuilder:validation:MinLength=1
	Model string `json:"model"`
	// Family is the candidate's model family.
	// +kubebuilder:validation:MinLength=1
	Family string `json:"family"`
}

// TierModels is a tier's mapping: the authored form is either a plain model string (one candidate whose family is the
// provider's name) or a list of candidates (ADR-0181 §1). It round-trips in the form it was written, so an existing
// provider stays valid unchanged. The schema is scoped open (string or list) on this value only; the shape is checked
// when the control plane decodes it (the resolver refuses the provider) and at authoring time by validate.py.
// +kubebuilder:validation:Schemaless
// +kubebuilder:pruning:PreserveUnknownFields
// +kubebuilder:validation:Type=""
type TierModels struct {
	// Model is set when the tier was written as a plain string.
	Model string `json:"-"`
	// Candidates is set when the tier was written as a list.
	Candidates []ModelCandidate `json:"-"`
}

// List returns the tier's candidates; a plain string is one candidate of family fallback.
func (t TierModels) List(fallback string) []ModelCandidate {
	if t.Model != "" {
		return []ModelCandidate{{Model: t.Model, Family: fallback}}
	}
	return t.Candidates
}

// MarshalJSON writes the tier in the form it was authored.
func (t TierModels) MarshalJSON() ([]byte, error) {
	if t.Candidates != nil {
		return json.Marshal(t.Candidates)
	}
	return json.Marshal(t.Model)
}

// UnmarshalJSON accepts a non-empty string or a non-empty list of {model, family} with unique, non-empty models.
func (t *TierModels) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err == nil {
		if s == "" {
			return fmt.Errorf("a tier's model must not be empty")
		}
		*t = TierModels{Model: s}
		return nil
	}
	var list []ModelCandidate
	if err := json.Unmarshal(b, &list); err != nil {
		return fmt.Errorf("a tier maps to a model string or a list of {model, family}: %w", err)
	}
	if len(list) == 0 {
		return fmt.Errorf("a tier's candidate list must not be empty")
	}
	seen := map[string]bool{}
	for i, c := range list {
		if c.Model == "" || c.Family == "" {
			return fmt.Errorf("candidate %d needs a model and a family", i)
		}
		if seen[c.Model] {
			return fmt.Errorf("candidate model %q is listed twice", c.Model)
		}
		seen[c.Model] = true
	}
	*t = TierModels{Candidates: list}
	return nil
}

// +kubebuilder:object:root=true
// +kubebuilder:resource:scope=Namespaced
// +kubebuilder:printcolumn:name="Type",type=string,JSONPath=".spec.type"
// +kubebuilder:printcolumn:name="Default",type=boolean,JSONPath=".spec.default"

// ModelProvider is a definition CRD: how a model tier maps to a vendor's models (ADR-0116 §1). It is a KRM resource
// applied from the repository's model-providers/*.yaml; the control plane resolves it from the API server, never the
// filesystem (AGENTS.md rule 22). Agents declare a tier, never a vendor or model name (rule 17).
type ModelProvider struct {
	metav1.TypeMeta `json:",inline"`

	// metadata is a standard object metadata
	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`

	// spec defines the desired state of ModelProvider
	// +required
	Spec ModelProviderSpec `json:"spec"`
}

// +kubebuilder:object:root=true

// ModelProviderList contains a list of ModelProvider
type ModelProviderList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitzero"`
	Items           []ModelProvider `json:"items"`
}

func init() {
	SchemeBuilder.Register(func(s *runtime.Scheme) error {
		s.AddKnownTypes(SchemeGroupVersion, &ModelProvider{}, &ModelProviderList{})
		return nil
	})
}

// TierStrings maps tiers authored as plain model strings (a convenience for code and tests building a provider).
func TierStrings(m map[string]string) map[string]TierModels {
	if m == nil {
		return nil
	}
	out := make(map[string]TierModels, len(m))
	for k, v := range m {
		out[k] = TierModels{Model: v}
	}
	return out
}
