# ADR-0116: Model providers and sandbox profiles are definition CRDs

- **Status:** Accepted
- **Date:** 2026-11-28
- **Extends:** ADR-0115 (configuration is a resource), ADR-0080 (the run job / model proxy), ADR-0019 (sandbox
  profiles), ADR-0014 (tiers)
- **Corrects:** the file/flag inputs for model and sandbox configuration (AGENTS.md §4 C2)

## Context

C1 (ADR-0115) made `Repository` and `Source` definition CRDs. Two more configuration kinds are still files and a flag:

- **`ModelProvider`** — `model-providers/providers.yaml`, plus the UI chat's `--chat-model` flag (`tier:fast`).
- **`SandboxProfile`** — `sandbox-profiles/profiles.yaml`, plus the bare `sandboxRef` name on a repository.

Neither is read from disk at runtime **yet** (the model proxy uses a fake upstream; `runtime.SessionSpec.Profile` is
never set), so neither is a live rule-22 violation. But rule 22 requires them to be CRDs **before** they gain a runtime
read, and rule 17 requires the **tier → model** mapping to live on the `ModelProvider`, not in a flag. This increment
makes both CRDs and gives each its real consumer, so the definition is a resource end to end.

## Decision

### 1. Both are fully-typed definition CRDs

`ModelProvider` and `SandboxProfile` become namespaced, spec-only CRDs in `factory.ai-dlc.io/v1alpha1`, **fully typed**
(no spec-level `x-kubernetes-preserve-unknown-fields`; scoped open fields only where a value is genuinely per-vendor —
`SandboxProfile.tools[].via.with`, whose shape depends on the `via.type`). Each has a Kubernetes-backed `K8sResolver`
(the C1/`ArtifactType` pattern). The `model-providers/*.yaml` and `sandbox-profiles/*.yaml` files are the **source of
truth to apply** as CRs, never a runtime input.

### 2. The model proxy resolves a tier through a `ModelProvider` (rule 17)

An agent or a chat client requests a **tier** (`tier:fast`) or names an agent — never a vendor or a model. The model
proxy resolves the request's `model` to a concrete `(provider, model)` through the `ModelProvider`s: `agentModels[agent]`
when the request names an agent, else `models[tier]`; the provider is the one whose `default` is true, else the first
(in a deterministic order) whose secret resolves. The proxy rewrites the request's `model` to the concrete model,
forwards it to the upstream, and records the resolution as an **observed** fact (rule 14). `--chat-model` is **removed**:
a client requests a tier and the mapping is a resource. The proxy's `Upstream` stays an injectable port (the provider's
`baseUrl`/`secretRef` are what a real upstream uses; dev keeps the fake).

### 3. The session resolves the repository's `SandboxProfile` (rule 22)

A repository names its sandbox with `spec.sandboxRef`. The `Repository` port exposes that name, and the session resolves
the `SandboxProfile` **CR** and carries the **resolved** profile in the run job (not a bare name), so the data plane
applies a resource. The boundary contract (`contracts/runtime-session.md`) and the TypeScript port are updated to model
the resolved profile.

### 4. Wiring and flags

The composition root wires the two K8s resolvers and the proxy's provider resolver. `--chat-model` is **removed**.
Process/deployment flags (bind addresses, TLS, `--leader-elect`, `--namespace`, `--github-api`, the data-plane backend
paths/`--runner`/`--node`) stay flags/Helm values.

### 5. Deferred (C3): `ToolServer` and `KnowledgeSource`

`ToolServer` and `KnowledgeSource` are definition kinds with **no consumer** in v2 yet (MCP tool servers and external
knowledge are later increments). They are **not** migrated here — a CRD + resolver with no consumer is more than the
seam rule 13 allows. They become CRDs when they gain a runtime read.

## Consequences

- The factory's model mapping and sandbox definition are resources: change a `ModelProvider` or `SandboxProfile` CR and
  the factory follows, with no flag or file.
- The model proxy is the authoritative tier→model resolver (rule 17); a run still reaches it with a run-scoped token.
- The run job carries a resolved sandbox profile, so the data plane applies a resource rather than re-reading config.

## Alternatives considered

- **Keep `--chat-model`.** Rejected: rule 17 — the tier mapping belongs on the `ModelProvider`.
- **Resolve the profile in the data plane.** Rejected: the data plane has no authority and must not read definitions
  (rules 19, 22); the control plane resolves and delivers it.
- **Migrate `ToolServer`/`KnowledgeSource` now.** Rejected (rule 13): no consumer; a CRD with no reader is a seam we do
  not need yet.
