package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// RoleMappingSpec maps the IdP's OIDC group names to the factory's internal roles (ADR-0223). Internal roles are one
// vocabulary: they are the Kubernetes group strings a SubjectAccessReview checks and the role names a workflow gate's
// approvers list. Raw IdP groups never authorize anything.
type RoleMappingSpec struct {
	// Issuer is the exact OIDC issuer URL whose tokens this mapping applies to (a trailing slash is ignored).
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=2048
	// +kubebuilder:validation:XValidation:rule="self.trim() != ''",message="issuer must not be blank"
	Issuer string `json:"issuer"`
	// Roles maps an internal role to the IdP groups that grant it.
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=128
	Roles []RoleMappingEntry `json:"roles"`
}

// RoleMappingEntry is one internal role and the IdP groups that grant it.
// +kubebuilder:validation:XValidation:rule="self.name.trim().size() > 0 && !self.name.lowerAscii().startsWith('system:')",message="role name must be non-empty and must not start with system:"
// +kubebuilder:validation:XValidation:rule="self.groups.size() > 0 && self.groups.all(g, g.trim().size() > 0 && !g.lowerAscii().startsWith('system:'))",message="groups must be non-empty and must not start with system:"
type RoleMappingEntry struct {
	// Name is the internal role (used as the Kubernetes RBAC group and matched against gate approver roles).
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	Name string `json:"name"`
	// Groups are the IdP group names that grant the role.
	// +kubebuilder:validation:MinItems=1
	// +kubebuilder:validation:MaxItems=256
	// +kubebuilder:validation:items:MaxLength=253
	Groups []string `json:"groups"`
}

// +kubebuilder:object:root=true
// +kubebuilder:resource:scope=Namespaced
// +kubebuilder:printcolumn:name="Issuer",type=string,JSONPath=".spec.issuer"

// RoleMapping is a definition CRD (ADR-0223): maps IdP OIDC group names to the factory's internal roles, resolved from
// the API server (rule 22). Multiple RoleMappings in a namespace are unioned; only issuer-matched entries apply.
type RoleMapping struct {
	metav1.TypeMeta `json:",inline"`
	// +optional
	metav1.ObjectMeta `json:"metadata,omitzero"`
	// +required
	Spec RoleMappingSpec `json:"spec"`
}

// +kubebuilder:object:root=true

// RoleMappingList contains a list of RoleMapping.
type RoleMappingList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitzero"`
	Items           []RoleMapping `json:"items"`
}

func init() {
	SchemeBuilder.Register(func(s *runtime.Scheme) error {
		s.AddKnownTypes(SchemeGroupVersion, &RoleMapping{}, &RoleMappingList{})
		return nil
	})
}
