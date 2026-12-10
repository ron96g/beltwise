# ADR-0114: Units — one unit of work at a time

- **Status:** Accepted
- **Date:** 2026-11-28
- **Extends:** ADR-0101 (workflow engine and gates), ADR-0103 (check runs), ADR-0113 (artifacts and planning)
- **Inherited from:** the v1 reference implementation (`../software-factory`, ADR-0047)

## Context

A plan decomposes an item into **Units of work** — independently deliverable slices. v1's lesson (ADR-0047) is that a
single "implement" run does not deliver the whole approved scope, so the factory must **implement one Unit at a time**
and prove each Unit before review. In v2 the plan is a typed `implementation-plan` artifact (ADR-0113); this increment
adds the Unit manifest, the one-Unit-at-a-time execution, and a readiness check between Units.

## Decision

### 1. Units are a typed artifact, not a new kind

A `units-of-work` **`ArtifactType`** (a definition CRD, with a JSON Schema) carries the manifest:
`{ units: [{ id, title, dependsOn[], criteria[], obligations: [{ id, description, checks[] }] }] }`. The engine
**validates the manifest** (unique stable ids, acyclic dependencies, non-empty obligations, and every acceptance
criterion delivered by some Unit). A Unit is **derived** from the manifest and the resources — there is **no `Unit`
CRD and no stored per-Unit status** (v1 proved a second mutable copy is a mistake). The ledger is computed from the
item's runs, artifacts and checks.

### 2. One Unit per attempt

At a Unit-implementing stage, the engine selects the **next Unit whose dependencies are all ready** and starts one
`AgentRun` for it, carrying the **Unit id** (`AgentRun.spec.unit`). The run job tells the data plane which Unit it
implements (and that Unit's obligations). When no Unit remains, the stage advances.

The Unit stage is implemented by its agent, which it declares directly (`agentRef`) or on its single `step` (the
`factory-plan` shape); the compiler resolves that agent — and the step's `inputs`/`outputs` — onto the stage, so every
Unit run carries one, and it **rejects** a Unit stage whose agent cannot be resolved (ADR-0117 §3).

### 3. Each attempt reports a `unit-result`; a readiness check gates the Unit

A Unit's attempt publishes a typed **`unit-result`** artifact (`{ unit, outcome, obligations: [{ id, status, evidence[] }] }`,
schema-validated) through the `publish_artifact` tool (ADR-0113 §3). The engine then runs the Unit's **readiness
checks** — the named checks its obligations require (a `CheckRun`, ADR-0103). A Unit is **ready** only when its
`unit-result` is `complete` and its readiness checks pass; a failed check leaves the Unit not ready, and the stage does
not advance.

### 4. The completeness barrier

The item leaves the Unit stage **only when every Unit is ready**. A Unit that never becomes ready is a visible
incomplete state, never silently accepted (v1's ADR-0047 rationale).

### 5. Deferred (seams, not decisions)

Dependency-aware parallel Units, the full `parseUnitManifest` policy (an allowlist of permitted readiness checks and
budgets), per-Unit repair attempts, and the pre-review barrier's freshness/staleness rules are **deferred**. M15 is the
manifest, the one-at-a-time loop and a readiness check; it adds no authority (rule 8).

> **Update (ADR-0124).** The readiness-check **allowlist** is no longer deferred: the engine now validates a manifest's
> `<repository>/<check>` identities against the item's repositories (and the checks each declares), and the run is told
> the item's Repository CR names. Budgets and per-Unit repair attempts remain deferred.

Two further seams are named so they are not mistaken for decisions:

- **The structured acceptance-criteria source.** The plan's acceptance criteria are not yet a structured input in v2, so
  the engine calls `units.ParseUnitManifest(content, nil)` and enforces the manifest's structural rules only; the
  criterion-coverage rule is exercised by the pure parser, not the engine. Passing the plan's criteria so the engine
  itself rejects a manifest that does not deliver them is **deferred**.
- **Per-Unit phase presentation.** A Unit stage produces one `unit-result` per Unit, but the phase view's "one main
  artifact" model shows a single one (ADR-0112). Presenting a phase's multiple per-Unit artifacts is **deferred**.

## Consequences

- The factory finishes the approved scope before review, instead of reviewing a partial diff.
- Units are data (the manifest) and their progress is **derived**, so there is no second state to drift.
- The Unit loop reuses the typed-artifact and check machinery already built (ADR-0113, ADR-0103).

## Alternatives considered

- **A `Unit` CRD with a status.** Rejected: a mutable second copy drifts from the resources (ADR-0047).
- **One run for the whole plan.** Rejected: the run's completion is not proof the scope was delivered.
- **Parallel Units.** Deferred: sequential first, so dependencies and readiness are unambiguous.
