package auth

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"sigs.k8s.io/controller-runtime/pkg/client"

	factoryv1 "github.com/ron96g/beltwise/controlplane/api/v1alpha1"
)

// +kubebuilder:rbac:groups=factory.ai-dlc.io,resources=rolemappings,verbs=get;list;watch

// RoleMapper maps a verified principal's IdP groups to the factory's internal roles (ADR-0223). It is a narrow port
// (ISP): Authenticator verification is one concern, turning IdP group names into authority is another.
type RoleMapper interface {
	// Roles returns the internal roles granted by groups for issuer, deterministically ordered and deduplicated. An
	// error must fail closed: the caller refuses the request rather than falling back to the raw groups.
	Roles(ctx context.Context, issuer string, groups []string) ([]string, error)
}

// ErrRoleMapping is returned when the IdP-group-to-internal-role mapping could not be resolved. The request is
// refused (never falls back to the raw IdP groups, ADR-0223).
var ErrRoleMapping = errors.New("role mapping unavailable")

// MappingAuthenticator composes token verification with role mapping: the verified Principal keeps its raw IdP groups
// for display/audit and gains the mapped internal Roles that carry all authority (ADR-0223).
type MappingAuthenticator struct {
	Inner  Authenticator
	Mapper RoleMapper
}

// Authenticate verifies the token and resolves its mapped internal roles. A mapping error fails closed and is never
// replaced with the raw groups.
func (a *MappingAuthenticator) Authenticate(ctx context.Context, token string) (Principal, error) {
	if a == nil || a.Inner == nil {
		return Principal{}, ErrUnauthenticated
	}
	p, err := a.Inner.Authenticate(ctx, token)
	if err != nil {
		return Principal{}, err
	}
	if a.Mapper == nil {
		return Principal{}, fmt.Errorf("%w: no RoleMapper configured", ErrRoleMapping)
	}
	roles, err := a.Mapper.Roles(ctx, p.Issuer, p.Groups)
	if err != nil {
		return Principal{}, fmt.Errorf("%w: %v", ErrRoleMapping, err)
	}
	p.Roles = roles
	return p, nil
}

// K8sRoleMapper resolves RoleMapping definition CRs from the API server in one namespace (rule 22, ADR-0223). The
// reader is deliberately uncached in the composition root so a mapping change (a grant or a revocation) takes effect
// on the next request without a restart.
type K8sRoleMapper struct {
	Client    client.Reader
	Namespace string
}

// Roles lists the namespace's RoleMappings and maps groups for issuer.
func (m *K8sRoleMapper) Roles(ctx context.Context, issuer string, groups []string) ([]string, error) {
	if m == nil || m.Client == nil {
		return nil, errors.New("no RoleMapping reader configured")
	}
	if NormalizeIssuer(issuer) == "" || len(groups) == 0 {
		return nil, nil
	}
	var list factoryv1.RoleMappingList
	if err := m.Client.List(ctx, &list, client.InNamespace(m.Namespace)); err != nil {
		return nil, fmt.Errorf("list RoleMappings: %w", err)
	}
	return MapRoles(list.Items, issuer, groups), nil
}

// NormalizeIssuer trims surrounding whitespace and a trailing slash from an OIDC issuer URL, so a mapping authored as
// `https://idp.example/` matches a token whose `iss` is `https://idp.example` and vice versa (ADR-0223).
func NormalizeIssuer(issuer string) string {
	return strings.TrimRight(strings.TrimSpace(issuer), "/")
}

// MapRoles is the pure mapping rule (ADR-0223): union every RoleMapping whose issuer matches, grant a role only when
// the principal has one of its declared IdP groups, ignore malformed or `system:` declarations, and return the roles
// deduplicated in a deterministic (sorted) order. Unmapped groups grant nothing.
func MapRoles(mappings []factoryv1.RoleMapping, issuer string, groups []string) []string {
	want := NormalizeIssuer(issuer)
	if want == "" || len(groups) == 0 {
		return nil
	}
	have := make(map[string]struct{}, len(groups))
	for _, g := range groups {
		if validMappingName(g, true) {
			have[g] = struct{}{}
		}
	}
	if len(have) == 0 {
		return nil
	}
	roles := map[string]struct{}{}
	for _, m := range mappings {
		if NormalizeIssuer(m.Spec.Issuer) != want {
			continue
		}
		for _, entry := range m.Spec.Roles {
			if !validMappingName(entry.Name, true) {
				continue
			}
			for _, g := range entry.Groups {
				if !validMappingName(g, true) {
					continue
				}
				if _, ok := have[g]; ok {
					roles[entry.Name] = struct{}{}
					break
				}
			}
		}
	}
	if len(roles) == 0 {
		return nil
	}
	out := make([]string, 0, len(roles))
	for r := range roles {
		out = append(out, r)
	}
	sort.Strings(out)
	return out
}

// validMappingName rejects empty/blank names and the Kubernetes machine-identity prefix `system:` (defense in depth
// beside the CRD's CEL validation): such a declaration must never grant authority (ADR-0223).
func validMappingName(s string, rejectSystem bool) bool {
	if strings.TrimSpace(s) == "" {
		return false
	}
	if rejectSystem && strings.HasPrefix(strings.ToLower(s), "system:") {
		return false
	}
	return true
}
