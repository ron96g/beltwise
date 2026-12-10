# ADR-0115: Configuration is a resource — definition kinds are CRDs

- **Status:** Accepted
- **Date:** 2026-11-28
- **Extends:** ADR-0099 (two-plane architecture), ADR-0102 (workspace lifecycle), ADR-0103 (checks), ADR-0104 (outbox
  and sources), ADR-0113 (artifacts — the first definition CRD)
- **Corrects:** the file-backed `Repository` and `Source` resolvers (AGENTS.md §4 C1)

## Context

AGENTS.md rule 22 is unambiguous: **every kind is a Kubernetes custom resource**, the control plane runs in a cluster,
and it **resolves every definition from the API server** — it must never read a definition from the filesystem at
runtime, and a file-backed loader is not an acceptable seam for a kind. `ArtifactType` was migrated first (M14); its
`K8sResolver` is the reference.

Two definition kinds still violate the rule: **`Repository`** (`internal/repository/file_resolver.go`) and **`Source`**
(`internal/source/resolver.go`) read their `*.yaml` files from a `--repositories-root` / `--sources-root` directory at
runtime. Their ports already anticipated this — "a CRD-backed resolver is a later, drop-in implementation behind the same
port" (ADR-0102 §6, ADR-0104 §6) — so the migration is a swap of the adapter, not a redesign of the consumers.

## Decision

### 1. `Repository` and `Source` are definition CRDs

Both become namespaced, spec-only CRDs in group `factory.ai-dlc.io/v1alpha1` (like `ArtifactType`). The repository's
`repositories/*.yaml` and `sources/*.yaml` are the **source of truth to apply** — applied to the cluster as CRs — never
a runtime input (rule 22).

### 2. Kubernetes-backed resolvers replace the file resolvers

`repository.K8sResolver` and `source.K8sResolver` resolve a definition by `metadata.name` from the API server (the
`ArtifactType` pattern). They project the resource to the **same** port value the file resolver returned, so the
`Resolver` **ports are unchanged** and their consumers (workspace preparation, checks, the syncer, the comment handler)
are untouched. The source poller's listing capability did change: it is now the `Catalog` interface
(`Names(ctx) ([]string, error)`, deliberately outside `Resolver` — ISP) that lists the `Source` CRs; this is an
adapter/capability change, not a port change. The file-backed resolvers are **removed**, not left as dead code.

### 3. The spec is fully and strongly typed

A definition CRD declares **every** field of the definition's spec as a typed field, so the schema is the contract: an
unknown field is a validation error, not silently kept. There is **no** `x-kubernetes-preserve-unknown-fields` on the
spec. Only fields that are genuinely **per-vendor** stay open, and only on that sub-object: `Repository.observability`
(settings differ per monitoring backend) and `Source.connection`, `Source.sync.filter`, `Source.writeBack.issues.fields`
(settings differ per registered connector) — v1 marked exactly these `@preserveUnknownFields`. `spec.checks` is a typed
object map (`{ command, timeoutMs, resultFormat, rerunFailed, scoped }`); the string form is normalized in the
definitions. The rest of the definition — `index`, `context`, `verification`, `moduleScope`, `review`, `sandboxRef`,
`mapping`, `defaults`, `writeBack` — is typed now, not deferred.

### 4. Wiring and flags

The composition root wires the K8s resolvers (they need only the manager's client and the namespace). `--repositories-root`
and `--sources-root` are **removed** — there is no filesystem root for a definition. `--github-api` **stays**: it is a
deployment value (which GitHub API the connector talks to), not a definition; a per-source URL already lives on the
`Source` (`connection.url`). `--sync-interval` stays a process flag.

### 5. Deferred: the remaining definition kinds (C2)

`ModelProvider`, `SandboxProfile`, `ToolServer`, `KnowledgeSource` (and the Markdown `Agent`/`Skill` definitions) are
**not yet wired** in v2 — the model proxy uses a fake upstream and `runtime.RunSpec.Profile` is never set — so they are
not a runtime file read today. Migrating them (CRDs + resolvers + their consumers, e.g. the proxy resolving a tier
through a `ModelProvider`, the run job carrying a resolved `SandboxProfile`) is **C2**, deferred to its own increment.
There is **no `Sandbox` runtime kind** for now (`SandboxProfile` is the sandbox definition).

## Consequences

- The control plane holds **no definition state on disk**: a definition change is a CR change, watched like any resource.
- The `Resolver` ports did not change, so workspace preparation, checks, sync and comments keep working; only the
  poller's listing capability moved to the `Catalog` interface (`Names(ctx) ([]string, error)`).
- The authored definitions remain the single source of truth, applied as CRs; the demo installs them with `kubectl apply`.
- The definition schema is a **contract**: the full spec is typed, so a malformed or misspelled field is rejected at
  apply time; the only open fields are the per-vendor sub-objects named in §3.

## Alternatives considered

- **Keep the file resolvers as a fallback.** Rejected: rule 22 — a file-backed loader is not an acceptable seam for a kind.
- **Read the definitions from a mounted ConfigMap.** Rejected: still a file read at runtime, and a ConfigMap is not the
  resource model.
- **Preserve unknown fields on the spec (model only what the resolver reads).** Rejected: the schema would not be a
  contract and a misspelled field would be silently accepted; the spec is typed in full, with scoped exceptions only for
  the genuinely per-vendor sub-objects.
