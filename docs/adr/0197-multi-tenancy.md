# ADR-0197: Multi-tenancy — a namespace per tenant, OIDC identity, shared definitions with overrides

- **Status:** Proposed — amended by ADR-0223 (OIDC groups map to internal roles; the `SubjectAccessReview` uses mapped internal roles, §4)
- **Date:** 2026-12-05
- **Builds on:** AGENTS.md rule 9 (auth-ready, every resource namespaced), ADR-0115/0116 (definition CRDs and
  Kubernetes-backed resolvers), ADR-0132 (secrets as key selectors), ADR-0145 (durable transcripts), ADR-0174 (one
  data root), ADR-0135/0142 (`Principal` seam, console write routes), ADR-0169 (MCP server)

## Context

The factory runs as one installation used by one team. Every resource already carries `metadata.namespace` and every
entry point is shaped to take a `Principal` (rule 9), but nothing identifies the caller and nothing separates one team's
items, secrets, storage, model spend or console views from another's. Several teams should share one installation
without seeing or affecting each other's work, while reusing a common set of definitions.

## Decision

### 1. A tenant is a namespace

A tenant is one Kubernetes namespace. All runtime objects of a tenant (`WorkItem` and its children, `Discussion`,
`Explanation`, `Feedback`, `OutboxMessage`) live in it. A platform namespace (default `factory-system`, flag
`--platform-namespace`) holds the shared base definitions and the factory's own resources. There is no `Tenant` kind:
the namespace is the tenant, labelled `factory.ai-dlc.io/tenant=true` to opt in.

### 2. Definitions: shared base, per-tenant overrides

A definition resolver looks up a name in the item's namespace first and falls back to the platform namespace. A tenant
overrides a definition by applying one with the same name; it never edits the base. The resolution is recorded on the
run (`AgentRun.status.definitions` gains the namespace each definition resolved from). The resolver ports are
unchanged; the fallback is one composable resolver wrapping the existing Kubernetes-backed ones. The manifests
repository gains an overlay per tenant (ADR-0195).

### 3. Secrets stay in the referencing resource's namespace

A `secretRef` is read from the namespace of the resource that references it (ADR-0132, unchanged). A base
`ModelProvider` reads its key from the platform namespace; a tenant cannot reference a platform secret through its own
resource. The environment/`--env-file` fallback is disabled when more than one tenant is configured.

### 4. Identity: OIDC

The console server authenticates users with **OIDC** (authorization code + PKCE; issuer, client id and a `secretRef`
for the client secret are configuration). The control plane's UI listener verifies the ID/access token (JWKS, issuer,
audience, expiry) and builds a `Principal {subject, email, groups}`. Tenant membership comes from **Kubernetes RBAC**:
the UI API performs a `SubjectAccessReview` for the principal (user + groups from the token claims) on the target
namespace and verb, so access is granted by ordinary `RoleBinding`s (a `factory-viewer` and `factory-operator`
ClusterRole are shipped). Every read is scoped to the caller's tenants and every write route checks the verb; the
console never trusts a client-supplied namespace without the check. Decisions record the real principal instead of
`console (unauthenticated)`, and role-based gate approvers (ADR-0135) become enforced. Rivet and the MCP server act as
the calling principal. The runtime-facing listener is unchanged: run-scoped tokens, never OIDC.

### 5. Data-plane isolation

Under `--data-root`, mirrors, workspaces, sessions and caches move to `<root>/<namespace>/…`; sandbox profile caches and
toolchains are per tenant, never shared across tenants. Transcript reads require the namespace in the key and are
checked against the caller. A migration copies existing state into the platform namespace's subtree.

### 6. Quotas: `TenantPolicy`

A namespaced definition kind `TenantPolicy` (one per tenant) sets limits: model tokens and spend per window, concurrent
AgentRuns, CheckRuns and discussions. The model proxy counts usage per namespace (from the run-scoped token); the
engine checks concurrency before creating a run. A limit reached is a deterministic control-plane decision: the run is
queued, or the item goes `Blocked` with a readable reason — never failed silently. No policy → platform defaults.

### 7. Console

A tenant switcher in the header (the caller's permitted namespaces), persisted per user. Lists, counts, the board, the
"needs you" count and the SSE change stream are filtered to the selected tenant; events of other namespaces are never
sent to the browser.

## Plan

| # | Item |
|---|---|
| T1 | OIDC login in the console server; token verification and `Principal` on the UI listener; `SubjectAccessReview` scoping on every route; Rivet/MCP as the caller; enforced approver roles |
| T2 | Multi-namespace manager (watch labelled tenant namespaces); tenant-then-platform definition resolution recorded on the run |
| T3 | Per-namespace data roots, caches and toolchains; namespace-checked transcript reads; migration |
| T4 | `TenantPolicy` with proxy-side usage accounting and concurrency limits |
| T5 | Console tenant switcher; tenant-filtered views and change stream |

T1 comes first: without identity, tenancy is cosmetic.

## Consequences

- One installation serves several teams with isolated data, secrets, storage and budgets.
- Access is managed with standard Kubernetes RBAC; no bespoke user store.
- An OIDC provider becomes a deployment dependency; local development needs a dev issuer (e.g. Dex) or a documented
  insecure mode limited to loopback.
- Every UI route, read tool and stream must be audited for scoping; tests prove a cross-tenant read is refused.

## Later

Per-tenant model provider pools, tenant-level metrics and chargeback, cluster-per-tenant federation in the console.
