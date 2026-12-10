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

// SandboxProfileSpec is the SandboxProfile definition in full (ADR-0116 §1): the schema is the contract, so every field
// the authored definition declares is typed and an unknown field is rejected — there is no spec-level
// preserve-unknown-fields. Only `tools[].via.with` stays open, because its shape depends on `via.type`.
type SandboxProfileSpec struct {
	// Image is the container image the sandbox runs (adapter-specific; a local runtime may ignore it).
	// +optional
	Image string `json:"image,omitempty"`
	// Resources bounds the sandbox's CPU, memory, processes and wall-clock time.
	// +optional
	Resources *SandboxResources `json:"resources,omitempty"`
	// Network is what the sandbox may reach.
	// +optional
	Network *SandboxNetwork `json:"network,omitempty"`
	// Filesystem is how the sandbox's filesystem is laid out.
	// +optional
	Filesystem *SandboxFilesystem `json:"filesystem,omitempty"`
	// User is the sandbox's user (e.g. "1000:1000").
	// +optional
	User string `json:"user,omitempty"`
	// Isolation is the container runtime the profile's pods run under on the kubernetes backend (ADR-0198): a
	// registered isolation class. Absent means gvisor; runc needs acceptWeakerIsolation; a class the cluster cannot
	// serve is refused, never downgraded.
	// +optional
	Isolation *SandboxIsolation `json:"isolation,omitempty"`
	// Env are plain values set for every command in the sandbox (never secrets; ADR-0033).
	// +optional
	Env map[string]string `json:"env,omitempty"`
	// Tools are the binaries the profile promises the sandbox provides (ADR-0088).
	// +optional
	Tools []SandboxTool `json:"tools,omitempty"`
	// AcceptWeakerIsolation records that the reviewed profile accepts a runtime that cannot provide its declared
	// isolation (ADR-0080 §11).
	// +optional
	AcceptWeakerIsolation bool `json:"acceptWeakerIsolation,omitempty"`
	// Caches are persistent, writable caches the sandbox mounts from a factory-owned cache root, shared by every
	// sandbox of this profile (ADR-0151): e.g. the Go module and build caches. Each sets its env var to the mount.
	// +optional
	// +kubebuilder:validation:MaxItems=8
	Caches []SandboxCache `json:"caches,omitempty"`
}

// SandboxCache is one persistent cache of a profile.
type SandboxCache struct {
	// Name is the cache's directory name under the profile's cache root.
	// +kubebuilder:validation:Pattern=`^[a-z0-9][a-z0-9-]{0,62}$`
	Name string `json:"name"`
	// Env is the environment variable set to the cache's path in the sandbox (e.g. GOMODCACHE).
	// +kubebuilder:validation:Pattern=`^[A-Z_][A-Z0-9_]{0,63}$`
	Env string `json:"env"`
	// RunAccess is how an agent run on the kubernetes backend sees the cache (ADR-0205): readOnly (default) mounts the
	// profile's shared cache read-only, scratch gives the run a fresh writable per-pod directory (e.g. a build cache).
	// Checks always mount it writable.
	// +optional
	// +kubebuilder:validation:Enum=readOnly;scratch
	RunAccess string `json:"runAccess,omitempty"`
}

// SandboxResources bounds a sandbox's resources.
type SandboxResources struct {
	// CPU is the CPU limit (e.g. "2").
	// +optional
	CPU string `json:"cpu,omitempty"`
	// Memory is the memory limit (e.g. "4Gi").
	// +optional
	Memory string `json:"memory,omitempty"`
	// Pids is the process limit.
	// +optional
	Pids int `json:"pids,omitempty"`
	// Timeout is the wall-clock budget (e.g. "30m").
	// +optional
	Timeout string `json:"timeout,omitempty"`
}

// SandboxNetwork is what a sandbox may reach.
type SandboxNetwork struct {
	// Mode is the network mode (e.g. none, allowlist).
	// +optional
	Mode string `json:"mode,omitempty"`
	// Allow are the hosts an allowlist mode permits.
	// +optional
	Allow []string `json:"allow,omitempty"`
}

// SandboxFilesystem is how a sandbox's filesystem is laid out.
type SandboxFilesystem struct {
	// Workspace is where the item's code is mounted.
	// +optional
	Workspace string `json:"workspace,omitempty"`
	// RootReadOnly makes the sandbox's root filesystem read-only.
	// +optional
	RootReadOnly bool `json:"rootReadOnly,omitempty"`
	// Tmpfs are the paths backed by a temporary filesystem.
	// +optional
	Tmpfs []string `json:"tmpfs,omitempty"`
}

// SandboxTool is one binary a profile promises the sandbox provides (ADR-0088).
type SandboxTool struct {
	// Name is the tool's name.
	Name string `json:"name"`
	// Provides is the file whose presence is readiness, relative to the toolchain cache.
	// +optional
	Provides string `json:"provides,omitempty"`
	// Via is how the factory obtains the tool.
	Via SandboxToolVia `json:"via"`
}

// SandboxToolVia is how a tool is obtained. Its payload depends on `type` (a registered provisioner such as goInstall,
// or `command` as the escape hatch), so `with` is preserved-open (ADR-0116 §1); the rest is typed.
type SandboxToolVia struct {
	// Type selects the provisioner (the registry key).
	Type string `json:"type"`
	// With is the provisioner-specific payload, kept verbatim.
	// +optional
	// +kubebuilder:pruning:PreserveUnknownFields
	With runtime.RawExtension `json:"with,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:resource:scope=Namespaced
// +kubebuilder:printcolumn:name="Image",type=string,JSONPath=".spec.image"
// +kubebuilder:printcolumn:name="Isolation",type=string,JSONPath=".spec.isolation.class"

// SandboxProfile is a definition CRD: where agents may run commands and write code (ADR-0116 §1). It is a KRM resource
// applied from the repository's sandbox-profiles/*.yaml; the control plane resolves it from the API server, never the
// filesystem (AGENTS.md rule 22). It is the sandbox definition — there is no Sandbox runtime kind.
type SandboxProfile struct {
	metav1.TypeMeta `json:",inline"`

	// metadata is a standard object metadata
	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`

	// spec defines the desired state of SandboxProfile
	// +required
	Spec SandboxProfileSpec `json:"spec"`
}

// +kubebuilder:object:root=true

// SandboxProfileList contains a list of SandboxProfile
type SandboxProfileList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitzero"`
	Items           []SandboxProfile `json:"items"`
}

func init() {
	SchemeBuilder.Register(func(s *runtime.Scheme) error {
		s.AddKnownTypes(SchemeGroupVersion, &SandboxProfile{}, &SandboxProfileList{})
		return nil
	})
}

// SandboxIsolation names a profile's isolation class (ADR-0198 §1).
type SandboxIsolation struct {
	// Class is a registered isolation class: gvisor, kata or runc.
	// +kubebuilder:validation:Pattern=`^[a-z][a-z0-9-]{0,31}$`
	Class string `json:"class"`
	// RuntimeClassName overrides the cluster RuntimeClass the class maps to; empty uses the deployment's mapping.
	// +optional
	// +kubebuilder:validation:MaxLength=253
	RuntimeClassName string `json:"runtimeClassName,omitempty"`
}

// IsolationStatus is the isolation a run or check effectively got (ADR-0198 §4, ADR-0080 §11).
type IsolationStatus struct {
	// Class is the isolation class (gvisor, kata, runc; bwrap on the bwrap backend).
	Class string `json:"class"`
	// RuntimeClass is the cluster RuntimeClass the pod ran under; empty for the default runtime or bwrap.
	// +optional
	RuntimeClass string `json:"runtimeClass,omitempty"`
	// CanaryExempt names the network-canary probes the operator exempted for the pod's cluster (kind only,
	// ADR-0187 §5): what the isolation was NOT checked for.
	// +optional
	CanaryExempt []string `json:"canaryExempt,omitempty"`
}
