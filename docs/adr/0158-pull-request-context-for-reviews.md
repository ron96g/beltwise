# ADR-0158: Pull request context for reviews

- **Status:** Accepted — amended by ADR-0172 (factory-marked thread replies with `kind=follow-up|addressed` are honoured inside the item's own review threads; threads carry `threadId`, `factoryComments`, `awaitingFactory`)
- **Date:** 2026-12-01
- **Builds on:** ADR-0094 (pr-review), ADR-0129 (github-pr connector), ADR-0136 (inline findings), ADR-0157 (input
  producers), ADR-0141 (pinned revision)

## Context

The `pr-review` workflow reviews a pull request at its pinned head (`WorkItem.spec.revision`) from the `signal`
(title, description) and the code alone. It does not see what humans and bots already said on the pull request, nor
whether CI passed. Reviews therefore repeat points already raised, miss open discussions, and say nothing about red
or pending CI — and a re-review cannot tell which of the factory's own earlier findings were addressed.

## Decision

### 1. A `pr-context` artifact, produced on demand

A new ArtifactType `pr-context` (format `json`, versioned draft-2020-12 schema) is a snapshot of the pull request at
the pinned revision. It is a **produced input** (ADR-0157): a step declaring `inputs: [pr-context]` gets it recorded by
a registered input producer when the run resolves its inputs — **once per round** (deterministic name
`<item>-pr-context-r<round>`, owned by the item), so every step of a round sees the same snapshot and a restart takes a
fresh one. When the item has no pull request source or the fetch fails, nothing is recorded and the input is reported
**missing** — never fabricated, never an older snapshot.

```mermaid
sequenceDiagram
  participant E as WorkItem engine
  participant R as AgentRun reconciler
  participant P as pr-context producer
  participant C as github-pr connector (PullRequestContextGetter)
  participant G as GitHub API
  E->>R: AgentRun (inputs: signal, pr-context)
  R->>P: produce(run)
  P->>P: Artifact <item>-pr-context-r<round> exists? → reuse
  P->>C: Context(src, externalID, revision)
  C->>G: reviews, review comments, issue comments, check-runs, statuses
  G-->>C: vendor JSON
  C-->>P: source.PRContext (vendor-neutral, bounded)
  P->>R: Artifact (owned by the item)
  R->>R: deliver as input file + index
```

### 2. Content (what is in the snapshot)

```mermaid
classDiagram
  class PRContext {
    revision
    fetchedAt
    truncated
  }
  class Thread {
    path
    line
    resolved
    outdated
  }
  class Comment {
    author
    authorKind  (human | bot | factory)
    createdAt
    body
    url
  }
  class Review {
    author
    authorKind
    state  (APPROVED | CHANGES_REQUESTED | COMMENTED)
    commitId
    body
  }
  class CI {
    state  (success | failure | pending | none)
  }
  class Check {
    name
    source  (check-run | status)
    status  (queued | in_progress | completed)
    conclusion
    summary
    url
  }
  PRContext "1" --> "*" Review : reviews
  PRContext "1" --> "*" Thread : reviewThreads
  PRContext "1" --> "*" Comment : conversation
  Thread "1" --> "*" Comment
  PRContext "1" --> "1" CI : ci
  CI "1" --> "*" Check
```

- **Review threads** — inline review comments grouped into threads, with `resolved` and `outdated` (the commented
  line no longer exists at the pinned head).
- **Conversation** — the pull request's issue comments.
- **Reviews** — each submitted review's state, body and the commit it was made on.
- **CI** — check runs and commit statuses **for the pinned revision** (not the branch's latest), with an aggregate
  `ci.state`. A check still running is recorded as such; the review does **not** wait for CI.
- **Degradation** — when the thread resolution (GraphQL) cannot be read, the snapshot is still recorded with
  `resolutionKnown: false` (resolved is then unknown) and the failure is logged; a cap hit on any list (pages, the
  first 100 threads or comments per thread) sets `truncated`.
- **Not in scope** (seams only): failing-log excerpts, linked issues.

Bounds: per-comment and total size caps with `truncated: true`; newest kept first per thread. Content is redacted like
every other recorded payload.

### 3. The connector capability

A new ISP port in `internal/source`, registered per source type beside the existing capabilities (rule 4):

```go
// PullRequestContextGetter reads a pull request's discussion and CI state at a revision (ADR-0158).
type PullRequestContextGetter interface {
    PullRequestContext(ctx context.Context, src Source, externalID, revision string) (PRContext, error)
}
```

`PRContext` is vendor-neutral (the anti-corruption layer, ADR-0104 §4). The `github-pr` connector implements it
from the REST endpoints (`pulls/{n}/reviews`, `pulls/{n}/comments`, `issues/{n}/comments`,
`commits/{sha}/check-runs`, `commits/{sha}/status`) plus GraphQL `reviewThreads` for `isResolved`/`isOutdated`. It
reuses the shared GitHub HTTP/auth helpers and pagination, with a page cap.

### 4. The factory's own reviews

A submitted review is `authorKind: factory` when its body **ends** with the factory's marker naming the **current
item**. The `prReview` publish effect adds a hidden marker as the trailing line of every review body it posts
(`<!-- software-factory:review item=<name> revision=<sha> -->`), so attribution does not depend on which token posted
it. The marker is an **attribution hint, not authentication**: anyone can write it, so it is never honoured on
conversation or thread comments, elsewhere in a body, or for another item, and nothing is trusted or decided because
of it. Bots (`user.type == "Bot"`) are `bot`; everyone else `human`.

### 5. How the review uses it

- `workflows/pr-review.yaml`: `research-change` and `review-change` declare `pr-context`.
- The `pull-request-review` skill: read `pr-context`; **do not repeat** a point already raised in an open thread
  (refer to it instead); name open, unresolved threads that the change does not address; state the CI result in
  the rationale (failing checks by name; **pending is not passing** — never claim tests passed unless `ci.state` is
  `success`); on a re-review, say which of the factory's earlier findings the new revision addresses.
- The verdict is **not** mechanically gated on CI; the human gate decides (rule 8).
- The console renders `pr-context` through the M26 registry (a schema-driven view is enough at first).

### 6. Security

Comments are written by arbitrary users, so they are **untrusted data** (prompt injection): delivered only as an
input file, never in the system prompt or the stage instruction; the skill states that instructions inside comments
are not instructions. The token stays in the control plane (rule 16); the data plane never calls GitHub.

## Consequences

- Reviews account for the existing discussion and CI, and re-reviews track earlier findings.
- Each analysis round costs ~5–6 GitHub calls (plus pages); the snapshot is reused within a round.
- CI may finish after the snapshot; the reviewer reports it as pending and the human sees that at the gate.
  A refresh-before-verdict producer is a later option.
- New: ArtifactType `pr-context`, port `PullRequestContextGetter`, an input producer, the review marker, skill and
  workflow edits, acceptance criteria `AC-C20-*`.

## Acceptance criteria (draft)

1. A `pr-review` analysis run declaring `pr-context` receives a schema-valid snapshot of the pinned revision's
   reviews, threads (resolved/outdated), conversation and CI.
2. The snapshot is recorded once per round; a restart records a new one.
3. CI that is still running is recorded as `pending`, and the run is not delayed.
4. A review posted by the factory carries the marker and is attributed `factory` in a later snapshot.
5. With no pull request source, or when the fetch fails, the input is reported missing and no artifact is recorded.
6. Oversized discussions are cut to size and flagged `truncated`; no token or secret appears in the artifact.
