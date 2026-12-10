# ADR-0122: A run gets a writable checkout and exports its diff

- **Status:** Accepted
- **Date:** 2026-11-29
- **Extends:** ADR-0080 (§13 the export), ADR-0102 (workspace lifecycle), ADR-0118 (the host)

## Context

The bwrap backend mounted the item's pinned workspace **read-only** at `/workspace/<repository>` and ran the host in
`/session`, which held only the factory's materialized config and inputs. So an agent could **read** the code but had
**no writable checkout** to change, and `GitExporter` git-`init`ed the session directory and committed whatever was
there — meaning a run that changed no code could still export the factory's own delivery files as a "change". Live, the
implement stage produced no code and its export was a delivery file (`subagents.json`).

## Decision

### 1. A run gets a writable, self-contained checkout

At run start the run is given a **writable git checkout of its primary seed at the pinned commit** (a `--no-local`
clone with the remote removed — no alternates, no link back to the item's workspace), as the run's **working tree**.
The read-only `/workspace/<repository>` mount is **replaced** by it. It is prepared in a staging directory and renamed
into place, so it is crash-safe and idempotent (rule 6).

> **Update (ADR-0127).** The checkout's base is the item's **candidate commit** when the item has one, not always the
> pinned commit — so a later run (a review, a verify, a re-run of an implementing stage) sees the code an earlier run
> produced. A run whose item has no candidate yet still starts from the pinned seed exactly as described here.

### 2. The export is the checkout's change relative to the pinned base

The run's export is a **git bundle of the checkout's change relative to the commit the checkout started at** (the
pinned base): the agent's own commits plus any uncommitted change, folded into a commit on top of the base. The backend
tells the run its base (`FACTORY_BASE_COMMIT`, the pinned `seed.Commit`); the exporter bundles `HEAD` when `HEAD` is
ahead of the base and exports **nothing** when `HEAD` is the base and the tree is clean. An agent that commits its
change — the normal case — therefore still exports it (an earlier version only exported *uncommitted* changes, so a
committed change was invisible and the item got no candidate commit). The factory's own delivery files are excluded by
anchoring `.git/info/exclude` at the run root **before the agent runs**, so neither the agent's commits nor the
exporter's can include them as "code".

### 3. No authority, no leak

The data plane still holds only the run-scoped token; no git token enters the checkout; the run never writes `status`.
The control plane ingests the bundle into a bare mirror and records it as `status.candidateCommit`.

## Consequences

- An implementing run can produce a real code change, and the change is the item's candidate commit (a `check` gate or
  a `publish` stage then acts on it).
- A run that only reads produces no export — no delivery-file "phantom diff".
- Per-run isolation holds: every run starts from the pinned commit in its own checkout.

## Alternatives considered

- **Mount the workspace read-write.** Rejected: it would let one run mutate the item's shared pinned state (rule 6),
  and there would be no clean per-run diff.
- **Let the agent edit `/session` and export everything.** Rejected: the factory's delivery files leaked as "code".
