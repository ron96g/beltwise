// Package auth is the control plane's identity and authorization seam (ADR-0197 §4, ADR-0220 §1): it verifies an
// OIDC token into a Principal and checks a principal's access to a namespace's resources by SubjectAccessReview.
package auth

import (
	"context"
	"strings"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
)

// Principal is an authenticated human as the OIDC provider asserts them (ADR-0220 §1), with the IdP groups mapped to
// internal roles (ADR-0223). The UI listener builds it from a verified token; nothing downstream trusts a
// client-supplied name or role.
//
// Roles is authoritative for every authority check (SubjectAccessReview groups and gate approver roles); Groups keeps
// the raw IdP groups for display and audit only and is never used to authorize.
type Principal struct {
	Issuer      string   `json:"issuer"`
	Subject     string   `json:"subject"`
	Email       string   `json:"email,omitempty"`
	DisplayName string   `json:"displayName,omitempty"`
	Groups      []string `json:"groups,omitempty"`
	// Roles are the internal roles mapped from Groups by RoleMapping (ADR-0223).
	Roles []string `json:"roles,omitempty"`
}

// AuditName is the value recorded in human-written audit fields (decidedBy, author, activatedBy): it always carries
// the issuer and subject (`<issuer>#<subject>`) so two identities with the same email at different issuers (or a
// later recycled email) never collide in the audit record (ADR-0220 §1).
func (p Principal) AuditName() string {
	return p.Issuer + "#" + p.Subject
}

// Snapshot is the typed principal snapshot stored on resources (ADR-0220 §2).
func (p Principal) Snapshot() factoryv1.PrincipalSnapshot {
	return factoryv1.PrincipalSnapshot{
		Issuer:      p.Issuer,
		Subject:     p.Subject,
		Email:       p.Email,
		DisplayName: p.DisplayName,
	}
}

// Same reports whether two principals are the same identity (issuer and subject).
func (p Principal) Same(other factoryv1.PrincipalSnapshot) bool {
	return p.Issuer != "" && p.Subject != "" && p.Issuer == other.Issuer && p.Subject == other.Subject
}

// IsHuman reports whether a principal snapshot can be a human owner (ADR-0220 §2): an empty issuer or a Kubernetes
// machine identity (a service account, a system principal) can never be, and agents/source sync never are.
func IsHuman(s factoryv1.PrincipalSnapshot) bool {
	if strings.TrimSpace(s.Issuer) == "" || strings.TrimSpace(s.Subject) == "" {
		return false
	}
	low := strings.ToLower(s.Issuer)
	if low == "machine" || low == "agent" || low == "source" {
		return false
	}
	return !strings.HasPrefix(s.Subject, "system:")
}

// IsHumanPrincipal reports whether a verified Principal may act as a human collaborator: a Kubernetes machine
// identity (a `system:` subject, raw group or mapped role) is refused before authorization or ownership (ADR-0220
// §1/§2, ADR-0223).
func (p Principal) IsHumanPrincipal() bool {
	if strings.HasPrefix(p.Subject, "system:") || p.Issuer == "" || p.Subject == "" {
		return false
	}
	for _, g := range p.Groups {
		if strings.HasPrefix(g, "system:") {
			return false
		}
	}
	for _, r := range p.Roles {
		if strings.HasPrefix(strings.ToLower(r), "system:") {
			return false
		}
	}
	return true
}

// PrincipalFrom returns the Principal a request was bound to (set by the UI listener's authentication seam).
func PrincipalFrom(ctx context.Context) (Principal, bool) {
	p, ok := ctx.Value(principalKey{}).(Principal)
	return p, ok
}

// WithPrincipal binds a verified Principal to a context.
func WithPrincipal(ctx context.Context, p Principal) context.Context {
	return context.WithValue(ctx, principalKey{}, p)
}

type principalKey struct{}
