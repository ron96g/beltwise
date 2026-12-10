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

// LocalRef is a typed reference to another resource in the same namespace.
type LocalRef struct {
	// Name of the referenced resource.
	Name string `json:"name"`
	// Namespace; defaults to the referring object's namespace.
	// +optional
	Namespace string `json:"namespace,omitempty"`
}

// SecretKeySelector selects one key of a Kubernetes Secret, like corev1 `secretKeyRef` (ADR-0132). The Secret is read
// from the referencing resource's namespace — there is no namespace field, so no cross-namespace reference. Only the
// reference appears in a resource; the value never does (AGENTS.md rule 16).
type SecretKeySelector struct {
	// Name of the Secret.
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`
	// Key within the Secret's data.
	// +kubebuilder:validation:MinLength=1
	Key string `json:"key"`
}
