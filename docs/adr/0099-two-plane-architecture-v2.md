# ADR-0099: Two-plane architecture (Go control plane, TypeScript data plane)

- **Status:** Accepted
- **Date:** 2026-11-28
- **Deciders:** project owner
- **Supersedes:** ADR-0004 (own resource store), ADR-0062 (check worker and cross-process coordination)
- **Extends:** ADR-0080 (AgentRuntime boundary)
- **Amends:** ADR-0077 (Kubernetes definitions backend)
- **Inherited from:** the v1 reference implementation (`../software-factory`)

## Context

v1 models everything as KRM resources but persists them in a hand-rolled SQLite store and reconciles them in TypeScript
inside one Next.js process. ADR-0004 already named the cost: *"We re-implement a small part of Kubernetes semantics:
resourceVersion, watch, owner cascade, and the status subresource."* ADR-0062 then re-built leases, a change feed and a
separate check worker. Meanwhile ADR-0080 split the factory (control) from the `AgentRuntime` (data) but kept both in
one process, and the agent loop is TypeScript (OpenCode, ADR-0060).

The resource model is genuinely Kubernetes-native; the control-plane logic is not idiomatic TypeScript; the data plane
already exists as TypeScript. This ADR fixes the split and makes it a **breaking second generation** in a new repository.

## Decision

### 1. Two planes, four interfaces

| Plane | Language | Contains | Must never |
|---|---|---|---|
| **Control plane** | Go | CRDs, webhooks, reconcilers, workflow, gates, approvals, outbox, store, secrets, connectors, checks | execute workload code; read workload-controlled configuration; treat runtime-reported data as observed fact |
| **Data plane** | TypeScript | the agent loop (OpenCode), the workspace, the toolchain, the sandbox | hold a long-lived secret; write `status`; hold authority (no gate/approval/publication decision) |

The interfaces between them are exactly four: the **run job API** (in), the **model proxy** (in), the **scoped tool
surface** (in), and the **export contract** (out). The wire contract lives in `contracts/` and is versioned
(`RUNTIME_PROTOCOL`).

### 2. The resource model is the store

Every kind is a CRD in group `factory.ai-dlc.io`. `spec` is written by humans and sync; `status` only by controllers
(status subresource). Optimistic concurrency is `resourceVersion`; ownership is `ownerReferences`; cross-process
coordination is `Lease`. Transcripts stay append-only in a separate store and large blobs (artifact bodies, exports)
stay out of etcd (the ~1.5 MB object limit). This supersedes ADR-0004 and most of ADR-0062.

The CRD schema is generated from Go types with `controller-gen` (this amends ADR-0077: CRDs are no longer generated from
the TypeScript model).

### 3. A session per item, an execution per run

The data plane is layered:

- a **session** (per work item, long-lived, suspendable) materializes the workspace(s) at pinned commits and the
  toolchain — warm, shared across the item's runs;
- an **execution** (per run, short-lived, isolated) runs one agent loop in its own sandbox and is disposed.

A session is **suspended** at a human gate and **resumed** from the pinned commit; no process waits on a human. This
keeps ADR-0080 §3's per-run isolation while giving the item a warm workspace.

### 4. The loop runs in the data plane

The execution runs the OpenCode loop autonomously and calls the factory's model proxy and scoped tool surface with a
**run-scoped token**. The control plane never issues individual tool calls; it authorizes them and records the observed
fact. Budgets, usage accounting (ADR-0052) and quota waits (ADR-0031) are authoritative at the proxy.

### 5. Job delivery: push for lifecycle, pull for results

The control plane **pushes** session lifecycle commands (create/suspend/resume/dispose) and run starts to the session's
API, so the data plane needs **no API-server credentials**. It **pulls** results (events, result, export) from the run
handle. Commands are idempotent and the session registry is durable.

### 6. v1 is a read-only reference

`../software-factory` is frozen. It is the behavioural reference and the source of the data-plane code (OpenCode host,
sandbox, model proxy, tool surface), which is **extracted and refactored**, not preserved. All new features are built in
this repository.

## Consequences

- The control plane gets watch, leases, GC, admission, and `kubectl` observability for free; the bespoke store, change
  feed, workspace lock and worker heartbeat retire.
- Two toolchains (Go, TypeScript) and a network boundary to test: the contract in `contracts/` plus fakes on both sides
  are mandatory.
- Moving the workflow/gate/planning engine to Go is the largest cost; it is not interface-shaped and is delivered last.
- The model proxy and tool surface stay in TypeScript (they are close to the tool implementations); moving them to Go is
  a later, optional step.

## Alternatives considered

- **Keep the TypeScript control plane; add CRDs only.** Rejected: leaves the reconciliation engine bespoke.
- **A pure Go rewrite.** Rejected: the agent loop is the OpenCode TypeScript SDK; the data plane cannot move.
- **Keep v1 evolving in place.** Rejected: the architecture change is fundamental; a frozen reference plus a clean v2 is
  clearer than a long migration.
- **A per-run runtime with no session.** Rejected: re-materializing the workspace every run loses warm caches and the
  item's pinned code state.
