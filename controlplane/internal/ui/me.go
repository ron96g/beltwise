package ui

import (
	"net/http"

	"github.com/ron96g/beltwise/controlplane/internal/auth"
)

// Me is the verified caller as the UI listener sees them (ADR-0223): the raw IdP groups for display/audit and the
// mapped internal roles that carry all authority. The console's /api/auth/me and Rivet's page context read it.
type Me struct {
	Issuer      string   `json:"issuer"`
	Subject     string   `json:"subject"`
	Email       string   `json:"email,omitempty"`
	DisplayName string   `json:"displayName,omitempty"`
	Groups      []string `json:"groups,omitempty"`
	Roles       []string `json:"roles,omitempty"`
}

// me returns the authenticated caller's own verified principal (raw groups + mapped roles). It is self-introspection,
// so it needs no namespace RBAC; in the loopback unauthenticated mode there is no principal and it answers 401.
func (h *Handler) me(w http.ResponseWriter, r *http.Request) {
	p, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		http.Error(w, "unauthenticated", http.StatusUnauthorized)
		return
	}
	writeJSON(w, Me{
		Issuer:      p.Issuer,
		Subject:     p.Subject,
		Email:       p.Email,
		DisplayName: p.DisplayName,
		Groups:      p.Groups,
		Roles:       p.Roles,
	})
}
