# ADR-0128: The run base is resolved at run start, not frozen at creation

- **Status:** Accepted
- **Date:** 2026-11-29
- **Refines:** ADR-0127 (a later run starts from the candidate), ADR-0122 (the run checkout and the export)
- **Supersedes in part:** ADR-0127 §1 — "the engine sets `AgentRun.spec.candidate` on every run it creates" becomes "the
  `AgentRun` controller resolves the base at run start from the item's current candidate".

## Context

ADR-0127 gave every later run the item's candidate as its base, so a review, a verify or a re-run of an implementing
stage sees the code an earlier run produced. It implemented this by having the **engine** set `AgentRun.spec.candidate`
(a snapshot of `item.status.candidateCommit`) **when it created the run**.

Live, running the full `factory-plan`, the chaining still did not work: every run's base was the pinned commit
(`63bfc15`). The U1 implement run wrote `GET /healthz` (export `c391083`), but the U2 run and the code-review runs
checked out the base — the reviewer reported "the commit in `source-code` is not in the local object store" and
requested changes forever.

Two things caused it:

1. **A run is created once, and the candidate lands afterwards.** The engine creates a run under a deterministic name
   and never re-creates it; the run's export is ingested (and `item.status.candidateCommit` set) **after** creation. A
   value frozen at creation is therefore empty for a run whose base is a commit that appears later.
2. **The Unit stage never folded its export onto the item.** `applyRunResult` recorded the candidate for an agent or
   step stage, but the Unit-implementing stage did not, so after `implement` the item still had no candidate at all.

A creation-time snapshot is a second copy of a value the item already owns, and it drifts (ADR-0114 §1's lesson).

## Decision

### 1. The `AgentRun` controller resolves the base at run start, from the item

The run's **base commit** is resolved **when the run starts**, by the `AgentRun` controller, from the item's **current**
`status.candidateCommit` — falling back to the primary seed's pinned base when the item has none. It is a property of
the item, re-derived on every reconcile (rule 6), never held in memory; a restart re-derives the same base.

The engine no longer sets a candidate on the run: `AgentRun.spec.candidate` is **removed** (its resolution supersedes
it). The run records the commit it actually started at in **`AgentRun.status.baseCommit`** (written once, when the run
starts), so the run's export's base is observable (rule 14, ADR-0122 §2).

### 2. Once started, a run is not re-based

The resolution runs on every reconcile until the run has started; the backend already makes the run idempotent per run
name (a run directory, once prepared, is reattached, never re-checked-out — ADR-0109/0122 §1). So a candidate that
changes between the run's creation and its start is honoured, and a candidate that changes after the start is not.

### 3. Every run kind folds its export onto the item

`recordRunExport` (one definition, rule 20) folds a finished run's ingested commit onto the item as its candidate. It is
now called by the agent-stage, step-stage **and** unit-stage paths, so a Unit attempt's export chains into the next
Unit and into the code-review after the stage. A run that exports nothing (a review that only read) leaves the
candidate unchanged.

### 4. The guarantees are unchanged

The export is still the checkout's diff from **the run's resolved base** (ADR-0122 §2): a run that changes nothing
exports nothing, and a re-run exports its delta. The candidate's objects still come from the factory mirror
(`ingest.Locator`), located at start; a run whose candidate's mirror cannot be located **fails loudly**, never silently
reviewing the base. Per-run isolation and the no-authority/no-leak guarantees hold unchanged (ADR-0127 §4).

## Consequences

- A run that exists before an earlier run exported, but starts after, checks out that earlier run's commit — so the U2
  run and the code-review run see the code the implementer wrote, and a bounded review loop can converge.
- The run's base is a single value, resolved at start; there is no creation-time snapshot to drift.
- `AgentRun.spec.candidate` is gone; the resolved base is `AgentRun.status.baseCommit`.

## Alternatives considered

- **Keep `spec.candidate` and re-resolve at start.** Rejected: a creation-time snapshot alongside the item's current
  value is two sources for one fact; the run's own base is a **status** (observed), not a spec (desired).
- **Have the `AgentRun` controller write `item.status.candidateCommit`.** Rejected: the `WorkItem` controller owns the
  item's status (rule 5); the run controller records its export on the run, and the engine folds it onto the item.
- **Point the run at the candidate without a source for its objects.** Unchanged from ADR-0127: rejected — the objects
  live in the ingested mirror, which the controller locates at start.
