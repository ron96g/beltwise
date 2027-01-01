# ADR-0223: OIDC groups map to internal roles through RoleMapping definition CRs

- **Status:** Accepted
- **Date:** 2027-01-01
- **Amends:** ADR-0220 §1 (OIDC identity and role-based gate approvers), ADR-0197 §4 (OIDC identity and
  `SubjectAccessReview` scoping), ADR-0222 (Rivet's page-context viewer carries mapped internal `roles` beside raw
  groups)
- **Builds on:** ADR-0221 (collaboration keeps identity, owner and gate approvers), ADR-0222 (Rivet knows the
  signed-in user), ADR-0115 (definition CRDs resolved from the API server), AGENTS.md rule 22 (every kind is a CR)
- **Supersedes:** nothing

## Context

ADR-0220 §1 built the `Principal` from the OIDC token's `groups` claim and used those raw group strings directly for
every authority check: they were the Kubernetes groups sent in a `SubjectAccessReview`, and they were matched against a
gate's approver roles (`gate.approvers[].role`). That assumes the identity provider's group names are the factory's
role names.

In practice the IdP owns the group names and the factory cannot control them (`sso-tech-leads`, `engineering`, a
directory team path, …). Requiring operators to rename IdP groups or duplicate every workflow approver role is not
viable, and passing arbitrary IdP group strings into Kubernetes RBAC couples the cluster's authorization vocabulary to
an external directory.

## Decision

### 1. A `RoleMapping` definition CRD, resolved from the API server (rule 22)

Introduce a namespaced definition kind `RoleMapping` (`factory.ai-dlc.io/v1alpha1`, plural `rolemappings`) with a fully
typed spec:

```yaml
apiVersion: factory.ai-dlc.io/v1alpha1
kind: RoleMapping
metadata:
  name: example-idp
  namespace: default
spec:
  issuer: https://idp.example.com/realms/factory
  roles:
    - name: viewer
      groups: [sso-viewers]
    - name: operator
      groups: [sso-operators]
    - name: tech-lead
      groups: [sso-tech-leads]
    - name: developer
      groups: [sso-developers]
```

- `issuer` is the exact OIDC issuer URL the mapping applies to; a trailing slash is normalized on both sides before
  comparing. A token's issuer must match a mapping for its entries to apply.
- `roles[].name` is an **internal role**; `roles[].groups` are the IdP group names that grant it.
- Multiple `RoleMapping` objects in the namespace are **unioned**; a role declared by several objects/groups is
  deduplicated. Unknown/unmatched groups grant nothing.
- Validation rejects empty/whitespace-only names/groups and any role name or IdP group starting with `system:`
  (case-insensitive; CEL on the CRD or the mapper's defensive check), so a mapping can never manufacture a Kubernetes
  machine-identity group. The console's read-only resource browser lists `RoleMapping`s; `factory-viewer` and
  `factory-operator` may read (never write) `rolemappings`.
- It is a definition kind with **no controller and no status**: like the other definitions it is authored in Git,
  applied as a CR, and resolved from the API server — never read from the filesystem.
- The manager gets `get;list;watch` on `rolemappings` (kubebuilder RBAC marker).

### 2. One internal-role vocabulary

The mapped **internal roles are one vocabulary** used everywhere authority is expressed:

- they are the Kubernetes `Group:` strings sent in a `SubjectAccessReview` (and the strings a `RoleBinding` binds with
  `subjects: [{kind: Group, name: <internal role>}]` to the shipped `factory-viewer`/`factory-operator` ClusterRoles);
- they are the strings matched against a workflow gate's `approvers[].role` (direct decide route and inline-feedback
  submit path);
- they are what `/api/auth/me` (`GET /api/v1/auth/me`) and Rivet's page context expose as `roles`. Ownership
  snapshots (`PrincipalSnapshot {issuer, subject, email, displayName}`) remain identity-only and unchanged; the item
  detail exposes the snapshot, not roles.
- `RoleMapping` is a browsable definition kind in the console's read-only resource browser (and `factory-viewer` /
  `factory-operator` have read access to `rolemappings`, never write).

The raw OIDC `groups` stay on the `Principal` (and in `/api/auth/me` and Rivet's page context) for **display and audit
only**; they are never sent to a `SubjectAccessReview`, never matched against approver roles, and never authorize a
route.

### 3. Ports, fail-closed mapping, and wiring

- `auth.RoleMapper` is a narrow port (ISP): `Roles(ctx, issuer, groups) ([]string, error)`.
  `auth.K8sRoleMapper` lists the namespace's `RoleMapping` CRs from the API server and applies the pure rule
  (`auth.MapRoles`: issuer match, union, deterministic sorted output, malformed/`system:` entries ignored).
- `auth.MappingAuthenticator` wraps the OIDC `Authenticator`: it verifies the token, maps the raw groups to internal
  roles, keeps `Groups` for display and sets `Roles` (authoritative) on the `Principal`.
- **Fail closed:** if the mapping cannot be resolved (no mapper, list/API error), authentication/authorization is
  refused with `ErrRoleMapping` — the raw IdP groups are never used as a fallback. A principal whose raw groups or
  mapped roles contain `system:` is refused before authorization (`IsHumanPrincipal` checks both). No matching mapping
  yields no roles.
- The composition root wires `K8sRoleMapper` over `mgr.GetAPIReader()` (an uncached API-server reader) with the
  manager namespace, so a grant or revocation takes effect on the next request without a restart and without relying
  on an informer cache being synced for an authorization decision.
- The loopback unauthenticated mode is unchanged: no identity, no roles, collaboration disabled.

### 4. Console and Rivet

- The UI listener exposes `GET /api/v1/auth/me` (self-introspection of the verified principal: raw groups + mapped
  roles; no namespace RBAC). The console's `/api/auth/me` reads it with the session's token and returns `roles` beside
  `groups`; an unreachable UI API yields no roles (fail closed).
- Rivet's page context (`viewer`) carries `groups` (raw, display) and `roles` (mapped); the prompt note tells the
  assistant to match **roles** against a gate's approver roles and states that raw groups are informational and
  authority is still enforced server-side. `sanitizePageContext` still ignores any client-supplied viewer.
- A client cannot supply roles: every write route derives the principal, roles and actor from the verified token.

## Consequences

- Operators no longer rename IdP groups. They author a `RoleMapping` for their issuer (in the private manifests
  repository for real installations, or a generic example in `examples/quickstart/`) and bind the internal role names
  as Kubernetes `Group:` subjects in per-namespace `RoleBinding`s.
- A workflow gate's `approvers[].role` is now always an internal role; IdP group names in a mapping never appear in
  workflow definitions.
- Mapping is resolved per request from the API server; there is no controller, status or cache to invalidate. The
  cost is one namespace list of a small definition kind per authenticated request, bounded and acceptable for the UI
  listener's traffic.
- Existing installations migrating to this behaviour must add a `RoleMapping` (or their users have no internal roles
  and are refused) and bind internal roles as `Group` subjects instead of binding raw IdP groups.
- Acceptance criteria: new **AC-M45-13** (mapping, issuer matching, union/deduplication, fail closed, live resolution,
  no client-supplied roles, SAR and gate approver use roles only, `system:` refusal) with an envtest against the
  shipped CRDs/RBAC (`controlplane/test/acceptance/m45_role_mapping_test.go`) and unit tests
  (`controlplane/internal/auth/rolemapper_test.go`). **AC-M45-12** is updated for `roles` beside `groups` in Rivet's
  page context; M45 keeps its meaning and status.
