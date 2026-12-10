# ADR-0161: The factory addresses review feedback on the pull request it opened

- **Status:** Accepted (§3 amended by ADR-0164)
- **Date:** 2026-12-01
- **Builds on:** ADR-0117 §5 (publish), ADR-0127 (later runs start from the candidate), ADR-0129 §1 (publish effects),
  ADR-0132 (secret references), ADR-0135 (Action required), ADR-0156 (Blocked), ADR-0157/0158 (produced inputs,
  `pr-context`), ADR-0163 (forge neutrality)

## Context

`factory-plan` ended at `ship`: a human approved, a `pullRequest` effect opened a draft pull request, and the item was
Done. Review feedback on that pull request went nowhere: the pull request's number lived only in an OutboxMessage's
result, a second publish would have opened a second pull request, and the candidate was never pushed to a branch (the
payload proposed a bare commit). A live bug made it worse: a console-created (`manual`) item's publish retried forever
with "source type manual cannot open pull requests" while the item already read **Done**.

## Decision

```mermaid
flowchart LR
  ship["ship (human approval)"] -->|approve| await["await-feedback (watch gate)"]
  await -->|feedback| triage["triage-feedback: feedback-plan"]
  triage -->|human approves| address["address-feedback"]
  triage -->|reject| triage
  address --> review["feedback-review"] --> verify["feedback-verify"] -->|pass| ship
  await -->|merged| done((Done))
  await -->|closed| closed((Closed))
```

### 1. One pull request per item, recorded on the item

The `pullRequest` effect's payload names a deterministic branch `factory/<item>` and the item's repository. The
`publish-pr` handler pushes the candidate to that branch through a `BranchPusher` port (adapter: the factory mirror
holding the commit → `git push` to `Repository.spec.git.url`, credentials from `git.secretRef` through the credential
helper, **never forced**) and opens the pull request once. Its result is vendor-neutral (`{number, url, branch,
head}`). Once the item has recorded its pull request, a later publish carries the number and the handler only pushes:
an item never gets a second pull request. The engine records `WorkItem.status.pullRequest {number, url, branch, head,
state, seenReviewId, seenCommentId}` (status written only by the controller, rule 5).

### 2. A `watch` gate behaviour with a watcher registry

Waiting on something outside the factory is a new **gate behaviour**, `watch`, with a `watch.Registry` keyed by gate
type (rule 4). The engine calls the type's `Watcher.Observe(item)`; no outcome keeps the item **Waiting** (its message
says what for) and re-checks it after an interval; an outcome routes through the gate's routes. This is the one new
engine concept: none of the existing behaviours waits on an external state, and a dedicated behaviour keeps the PR
specifics out of the engine. `GateRoute.close` ends an item as **Closed** instead of Done.

The `pull-request-feedback` watcher (`internal/prfeedback`) folds the newest delivered `publish-pr` result onto
`status.pullRequest`, then reads the pull request's state (`PullRequestStatusGetter`, a new connector capability):
merged → `merged`, closed unmerged → `closed`. Otherwise it reads the discussion (`PullRequestContextGetter`, ADR-0158)
and reports `feedback` when there is a **human** review requesting changes or an unresolved **human** review thread
newer than the high-water marks; the factory's own marked reviews (ADR-0158 §4), bots and replies never count. The marks
move to the newest ids in the same status write as the stage entry, so the same feedback never starts two rounds.

```mermaid
sequenceDiagram
  participant E as WorkItem engine
  participant W as pull-request-feedback watcher
  participant O as OutboxMessages
  participant F as Forge (connector)
  E->>W: Observe(item)
  W->>O: newest delivered publish-pr
  W->>F: PullRequestStatus(number)
  W->>F: PullRequestContext(number)
  W-->>E: outcome feedback / merged / closed, or wait
  E->>E: one status write (marks + next stage)
```

### 3. Triage proposes, a human approves

`triage-feedback` runs the reviewer with the `pr-feedback-triage` skill on `pr-context` (now the item's own pull
request, with review and thread ids) and the approved plan, and publishes a schema-validated **`feedback-plan`**: per
thread or review, `address` (with the intended `change`), `reply-only` (with the `reply`) or `decline` (the `reason`).
A human-approval gate follows; a reject redoes the triage with the reason (ADR-0135). Comments stay untrusted data
(ADR-0158 §6).

### 4. Addressing reuses the construction stages' agents, not the Unit stage

The Unit stage's ledger spans rounds (ADR-0114), so re-entering `implement` would pass at once. The loop therefore has
its own step stages — `address-feedback` (developer), `feedback-review` (reviewer, looping back on
`changes-requested`) and `feedback-verify` (verifier + `verified-checks`) — and returns to `ship`. Every run starts from
the item's candidate, which is the head pushed to the pull request (ADR-0127). A head someone else pushed is not fetched
(seam); the non-forced push then fails visibly.

### 5. Each triaged entry is answered exactly once

`ship` also carries a `prFeedbackReplies` effect (artifactRef `feedback-plan`). It is a `publish.Expander`: one
`publish-pr-reply` message per entry, keyed by the entry (`<item>-prreply-<kind>-<id>`) rather than the round, so each
piece of feedback is answered once however often the item ships. A thread gets a reply in the thread through a new
`ReviewReplyPublisher` capability; a review gets a pull request comment through `CommentPublisher`. The address reply
names the pushed commit, a decline its reason. Resolving threads is a seam.

### 6. Merged is Done, closed is Closed

`await-feedback` routes `merged: {end: true}` and `closed: {close: true}`.

### 7. A publication that can never succeed blocks the item; a finished item has delivered its publications

A handler marks an error that retrying cannot fix with `outbox.Permanent` (no capability and no repository host, an
invalid payload, a forge 4xx other than 429 or a rate-limit 403); the outbox controller fails such a message at once,
for every handler alike. The engine blocks an item with a live Failed publication — **Blocked**, naming the message,
the action and the reason, shown in Action required like ADR-0156's Blocked — even an item that was Done. Ending an item
goes through one `finish` that keeps it **Waiting** while any of its publications is undelivered. A restart supersedes
the failed messages (they no longer block) and the fresh round publishes again. Transient errors keep the backoff.

### 8. A manual item opens its pull request on its repository's remote

`source.PullRequestTarget` picks the item's source when its type can open pull requests (`github`, `github-pr`), else
the host of the item's repository remote: `RepositoryHost` implementations are registered per hosting type
(`GitHubHost` recognises the GitHub instance of `--github-api`, github.com or an Enterprise server) and map
`git.url` to the connector's target with the repository's `git.secretRef` (ADR-0132; never stored or logged). The
handler, the watcher, the `pr-context` producer and the reply handler all use it. A `publish-pr` message enqueued before
its payload named the repository and branch takes them from its owning item, so an existing stuck message delivers.

### 9. The console

The UI API exposes `status.pullRequest` on the item; the header shows `PR #n` with its state, the waiting message is
the item's message, and `feedback-plan` renders through the renderer registry's schema-driven renderer.

## Addendum (architecture review of M37)

- **High-water marks.** A round starts only for a human changes-requested review or a human-rooted unresolved thread
  whose id is newer than `seenReviewId` / `seenCommentId`. A reply inside an older thread that is still open does
  **not** start a round (only thread roots count); the reviewer opens a new thread or requests changes again. When a
  round starts, both marks move to the newest ids observed.
- **Opening is idempotent.** Before opening, the handler asks an optional `PullRequestFinder` capability for an open pull
  request whose head is the item's branch (and asks again after an "already exists" rejection), and records it.
- **Reply keys carry a restart nonce.** The key is `<item>-prreply-<kind>-<id>[-<hash of status.restartHandled>]`: one
  reply per entry within a restart generation, and a restarted item answers again.
- **Errors.** A non-fast-forward push is permanent ("the PR branch … has diverged"); a 401 or a 422 on the head/base
  of a just-pushed branch is transient (bounded by the outbox's attempt cap); other 4xx are permanent. A git url with
  credentials (userinfo) is refused. A watch observation error is redacted, and an unchanged wait writes no status.
- Done and delivery: ADR-0162.

## Consequences

- `factory-plan` items no longer end at ship; they end when their pull request is merged or closed.
- Two new connector capabilities (`PullRequestStatusGetter`, `ReviewReplyPublisher`), registered for `github` and
  `github-pr`; the repository-host registry is keyed by hosting type, ready for GitLab (ADR-0163, F2).
- Workflows whose last stage publishes now finish only after delivery, and a permanently failed publication is visible.
- Seams: fetching a head someone else pushed, resolving threads, re-triggering on replies inside existing threads.
