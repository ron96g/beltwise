# ADR-0127: A later run starts from the candidate, not the pinned base

- **Status:** Accepted
- **Date:** 2026-11-29
- **Extends:** ADR-0122 (the run checkout and the export), ADR-0080 §13 (the export/ingest), ADR-0102 §3 (the workspace
  seed), ADR-0117 §4 (loops)
- **Supersedes in part:** ADR-0122 §1/§3 — "every run starts from the pinned commit" becomes "a run with no candidate
  starts from the pinned commit".

## Context

ADR-0122 gave every run a writable checkout of its primary seed at the **pinned** commit, and its export is that
checkout's diff. That is right for the **first** run of a stage, but wrong for every later one: an implementing run
publishes a change as the item's **candidate commit** (`WorkItem.status.candidateCommit`, ADR-0080 §13), yet the next
run is seeded from the pinned base again — so the next run **cannot see** the code the implementing run wrote.

Live, running the full `factory-plan`, this broke the review loop:

1. `implement` (the plan's Units) writes code and exports it — the item's candidate is `27222f4`.
2. `code-review` runs. Its checkout is detached at the **base** `63bfc15` — the review report says so itself: "the
   checkout at `/session` is detached at `63bfc15… — that is the base." The reviewer cannot see `27222f4`.
3. The reviewer requests changes; the loop (ADR-0117 §4) sends the item back to `implement`, which re-runs **from the
   base again** and reproduces the same code; the review requests changes again…
4. The item fails: `stage "code-review" exceeded its loop limit of 2 attempt(s)`.

The candidate commit is **never fed forward**. A review of code it cannot see is worthless; a bounded loop that always
sees the same base can never converge.

## Decision

### 1. A run starts from the item's current candidate when one exists

A run's **base commit** is the item's **candidate** when the item has one, else its workspace's pinned base
(`AgentRun.spec.candidate`, set by the engine from `item.status.candidateCommit`; the run job carries it as the seed's
commit, which the backend already delivers as `FACTORY_BASE_COMMIT`). The engine sets it on **every** run it creates —
the code-review, the verify, and any **re-run** of an implementing stage (including each next Unit) — so a later run
sees the code an earlier run produced. A run of the item's first stage has no candidate and keeps the pinned base.

> **Update (ADR-0128).** The base is resolved by the **`AgentRun` controller at run start** from the item's current
> `status.candidateCommit`, not frozen on the run at creation: the engine creates a run once and the export lands
> afterwards, so a creation-time snapshot left every later run on the pinned base (the live bug). `AgentRun.spec.candidate`
> is removed; the resolved base is `AgentRun.status.baseCommit`, and the Unit stage now folds its export onto the item too.

The engine derives it on every reconcile (rule 6): it is a property of the item, never in-memory state, so a restart
re-derives the same base.

### 2. The export stays the diff from **that run's** base (ADR-0122 §2, base = the candidate)

The run's export is its checkout's change **relative to the commit it started at** — now the candidate. The
consequences ADR-0122 §2 established hold unchanged, with the base moved forward:

- a re-run that changes **nothing** exports nothing (a review that only reads produces no candidate);
- a re-run that changes **something** exports its **delta** (only the new change, not the whole candidate again).

### 3. The candidate's objects come from the factory mirror

The candidate lives in the factory-owned **bare mirror** the implementing run's export was ingested into
(ADR-0080 §13) — not in the read-only workspace (ADR-0102 §4). So:

- the ingest lands the fetched commit on a **branch** (`refs/heads/factory`), not only on `FETCH_HEAD`, so the mirror is
  a normal, **clonable** repository (a clone transfers only `refs/heads/*` objects);
- the `AgentRun` controller locates the mirror that holds the candidate (`ingest.Locator`, the same scan the check
  sandbox already uses — one definition, rule 20) and seeds the run's primary seed from it. A run whose candidate's
  mirror cannot be located **fails loudly**, never silently reviews the base.

The seed's shape is unchanged (`repository@commit`); only its `commit` and `path` move to the candidate and the mirror.

### 4. The guarantees are unchanged

Per-run isolation holds: every run still gets its own fresh, self-contained clone (alternates never borrowed, the
remote dropped). The data plane still holds only the run-scoped token — no git token enters the checkout — and never
writes `status`; the control plane still ingests the bundle as untrusted input and records `candidateCommit`
(ADR-0122 §3, rules 16/19).

## Consequences

- A review, a verify and a re-implement run see the code that was written, so a bounded review loop can converge instead
  of spinning on an unchanged base.
- The export's meaning is unchanged — the change relative to the commit the run started at — so "a run that reads
  exports nothing" and "a re-run exports its delta" both hold.
- A mirror is now a first-class seed source, shared by the run checkout and the check sandbox (`ingest.Locate`).
- Deferred: garbage-collecting mirrors, and choosing a candidate by anything other than "the item's latest" (a
  per-stage base) are seams, not decisions.

## Alternatives considered

- **Mount the workspace read-write and fetch the candidate into it.** Rejected: it mutates the item's shared pinned
  state (rule 6) and couples the workspace to the ingest; per-run isolation is the point.
- **Point the run at the candidate without a source for its objects.** Rejected: the workspace does not contain the
  candidate; the objects live in the ingested mirror.
- **Let the reviewer run against the base and diff the candidate separately.** Rejected: the reviewer must see and run
  the candidate as a checkout (ADR-0080 §6); a report computed from a base checkout is not a review of the change.
- **Keep `FETCH_HEAD`-only mirrors and materialize a worktree.** Rejected: the run's checkout must be self-contained
  (no borrowed alternates, ADR-0122 §1), which a `worktree` of the mirror is not; a clone of a branch is.
