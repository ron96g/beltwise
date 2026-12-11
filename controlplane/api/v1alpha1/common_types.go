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

// ForgeAuth is a credential minted from a referenced secret instead of being the secret's value (ADR-0222). The type
// is extended by registration (a credential provider per type); githubApp is the first.
// +kubebuilder:validation:XValidation:rule="self.type != 'githubApp' || has(self.githubApp)",message="auth.type githubApp requires auth.githubApp"
type ForgeAuth struct {
	// Type is the registered credential provider.
	// +kubebuilder:validation:Enum=githubApp
	Type string `json:"type"`
	// GitHubApp authenticates as a GitHub App installation.
	// +optional
	GitHubApp *GitHubAppAuth `json:"githubApp,omitempty"`
}

// GitHubAppAuth identifies a GitHub App and the installation whose token the factory mints. The identifiers are not
// secrets; the private key is referenced only (rule 16).
// +kubebuilder:validation:XValidation:rule="has(self.clientId) != has(self.appId)",message="githubApp needs exactly one of clientId and appId"
type GitHubAppAuth struct {
	// ClientID is the App's client ID (the JWT issuer).
	// +optional
	// +kubebuilder:validation:MinLength=1
	ClientID string `json:"clientId,omitempty"`
	// AppID is the App's numeric ID (the JWT issuer when no client ID is set).
	// +optional
	// +kubebuilder:validation:Pattern=`^[0-9]+$`
	AppID string `json:"appId,omitempty"`
	// InstallationID is the App installation; discovered from the repository or its owner when absent.
	// +optional
	// +kubebuilder:validation:Pattern=`^[0-9]+$`
	InstallationID string `json:"installationId,omitempty"`
	// PrivateKeySecretRef selects the Secret key holding the App's PEM private key.
	PrivateKeySecretRef SecretKeySelector `json:"privateKeySecretRef"`
}
