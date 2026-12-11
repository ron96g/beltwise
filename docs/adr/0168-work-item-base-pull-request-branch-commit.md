# ADR-0168: A work item can start from a pull request, a branch or a commit

- **Status:** Accepted (design; implemented after F1 — see §8)
- **Date:** 2026-12-01
- **Builds on:** ADR-0129 §3 (`spec.revision` pins an item's commit), ADR-0141 (upstream state, refresh, re-review at
  latest), ADR-0158 (`pr-context`), ADR-0157 (input producers), ADR-0161/0164 (one PR per item, feedback loop),
  ADR-0163 (forge neutrality), ADR-0130 (New item)

## Context

An item created in the console starts from its repository's pinned base (the default branch). Work often builds on
something not yet merged: a colleague's pull request that needs a follow-up, a feature branch, or a specific commit.
Today the factory cannot start there, and the discussion on such a pull request — which is exactly the context the
follow-up needs — never reaches the agents.

`pr-review` items already pin a pull request's head (`spec.revision`), and C20 already turns a pull request's reviews,
threads and CI into a `pr-context` artifact. This ADR generalises both to **any** work item.

## Decision

### 1. `spec.base` — what an item starts from

A WorkItem may declare a typed, optional **base** for one of its repositories:

```mermaid
classDiagram
  class WorkItemSpec {
    repositoryRefs[]
    base
    revision
  }
  class Base {
    repository
    kind  (pullRequest | branch | commit)
    pullRequest  (number)
    branch
    commit
  }
  WorkItemSpec "1" --> "0..1" Base
```

- `kind: pullRequest` — an **open** pull request of that repository (same repository, not a fork; see §4).
- `kind: branch` — a branch of that repository.
- `kind: commit` — a commit SHA reachable in that repository.
- `repository` must be one of `repositoryRefs`; other repositories keep their default base.
- `spec.base` is **immutable** after creation (CEL); only the re-pin action (§5) moves the pinned commit.

When the item is created, the control plane **resolves** the base to a commit and writes it to `spec.revision`
(the existing pin, ADR-0129 §3): a pull request's head SHA, a branch's tip, or the commit itself. The Workspace is
prepared at that commit (unchanged mechanism), so every run of the item starts there (ADR-0127).

Resolution goes through the repository host registry keyed by host type (ADR-0163, rule 24) — a `manual` item has no
source connector for the repository, so it cannot go through the item's source. An unresolvable base (closed or
unknown PR, missing branch or commit) refuses the creation with the reason; nothing is created.

### 2. Creating an item with a base

- **Console:** the New item form gains **Based on**: *default branch* (as today) / *pull request #* / *branch* /
  *commit*, validated live (the PR's title and head are shown before creating).
- **UI API:** `POST /api/v1/workitems` accepts `base` (UI listener only, SEC-15/16; spec-only, rule 5).
- Sources (`github`, `jira`, …) can set a base later through the same field; out of scope now.

### 3. The base's discussion is context — `base-context`

A registered input producer `base-context` (ADR-0157) records, **once per round**, the base as an artifact the
stages can declare:

- **pull request:** the `pr-context` shape (C20) for the base PR at the pinned revision — title, description, reviews,
  threads (resolved/outdated), conversation, CI — plus the PR's diff stats against its target;
- **branch / commit:** the ref, the commit, and the commits between the repository's default branch and the base
  (subjects and authors, bounded).

Comments stay **untrusted data** (ADR-0158 §6). `factory-plan` declares `base-context` on every agent stage
(planning, design, implement, review, verify, describe-change); a missing base means no artifact and no missing-input
noise (an item without a base simply does not get it).

### 4. Where the result goes: a stacked pull request

```mermaid
flowchart LR
  M[default branch] --> B[base PR #n<br/>branch feat/x]
  B --> S[factory PR<br/>factory/item → feat/x]
  B -->|base merged| M2[default branch]
  S -.->|retarget| M2
```

- **Base is a pull request:** the item's pull request (ADR-0161: one per item, never forced) targets the **base PR's
  head branch** — a stacked pull request that shows only the item's own commits. Its description links the base PR.
- **Base is a branch:** the pull request targets that branch.
- **Base is a commit:** the pull request targets the default branch.
- When the base PR is **merged**, the factory retargets its pull request to the base PR's target (usually the default
  branch) if the forge has not already done so; when the base PR is **closed unmerged**, the item shows it and a human
  decides (the stacked PR is never retargeted silently onto unrelated history).
- A base PR from a **fork** cannot be stacked on (the factory cannot target a branch in another repository): creation
  refuses it with the reason.

The M37 feedback loop applies to the stacked pull request unchanged.

### 5. When the base moves

The base is **pinned** at creation. The watcher/sync records the base's latest head in status (the ADR-0141
`upstream` pattern: `status.base {latest, observedAt, state}`); when it differs from the pin, the item shows **"base
outdated"** with a compare link. A human can **re-pin**: the item's `spec.revision` moves to the base's latest head and
the item restarts from the first stage in one action (ADR-0141's Re-review at latest, generalised). Re-pinning is
refused while a publication is in flight (ADR-0141). The factory never re-pins on its own.

### 6. Console

The item header shows **Based on PR #n** (or branch / commit) with the pinned SHA, the base's state (open / merged /
closed) and the outdated banner; the Result and stage views show the `base-context` through the renderer registry.

### 7. Scope (rule 13)

- One base per item, for one repository.
- Same-repository bases only (no forks).
- No automatic re-pinning; no automatic rebase of the item's commits onto a moved base (re-pin restarts the work).

### 8. Sequencing

Needs **F1** (ADR-0163): the repository host registry keyed by host type with the capabilities this uses — resolve a
PR/branch/commit, read a PR's context, open a PR against a given base branch, retarget a PR. Then **B1** implements
this ADR: `spec.base` + CEL, resolution at creation, the New item form and API, the `base-context` producer, the
stacked publish and retarget, the base watch and re-pin, console, acceptance tests with a fake GitHub server.

## Consequences

- Follow-up work on an unmerged pull request becomes a normal factory item, with the pull request's discussion as its
  context and a reviewable stacked pull request as its output.
- Items now carry one more pinned input (the base) that can go stale; staleness is visible and re-pinning is a
  deliberate human action.
- Works for GitLab once F2 registers the same host capabilities (merge requests as bases, stacked MRs).

## Amendment (2026-12-11): B1 split

B1 is implemented in two parts. **B1 core** (done): `spec.base` with CEL (immutable, the field matching `kind`
required, `repository` in `repositoryRefs`, and — so a CR applied by hand is pinned too — `spec.revision` required with a
base); resolution at creation through a `BaseResolver` registered per repository host type (`github`, `gitlab-mr`) on
the New item route, refusing a closed/unknown/fork change request or a missing branch/commit with nothing created; a
read-only `GET /api/v1/base-preview` for the form's live validation; the `base-context` producer (a change request's
`pr-context` at the pinned commit; a branch/commit's bounded log from the default branch via a `BaseLogReader`); the
console's Based on field and header. The base change request's diff stats (§3) are not recorded yet. **B1b**
(deferred): the stacked pull request and its retarget on merge (§4), the base watch `status.base`, re-pin and the
outdated banner (§5), and the base's state in the header (§6).
