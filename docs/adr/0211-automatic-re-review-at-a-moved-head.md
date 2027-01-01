# ADR-0211: Automatic re-review at a pull request's moved head, before the verdict

- **Status:** Accepted
- **Date:** 2026-12-09
- **Amends:** ADR-0141 §3 (re-review at latest is no longer only a human decision, when a repository opts in)
- **Amended by:** ADR-0186 (re-review at latest fetches the head first; §4's "no fetch here" is superseded — the
  automatic re-review shares the fetch, backs off with a Warning event when it fails)

## Context

A `pr-review` item is pinned at the head it reviews (ADR-0129 §3). When the pull request gets new commits while the
review is still analysing or waiting at its verdict gate, a human had to notice the outdated banner and click **Re-review
at latest** (M30); otherwise the verdict is decided on a stale head. After the review is posted, P2's `await-replies`
watcher (ADR-0172) already reacts to new commits.

## Decision

1. **Opt-in per repository.** `Repository.spec.pullRequests.review {autoRebase: bool (default false), settleSeconds?}`,
   resolved into `repository.Repository.AutoRebase`/`AutoRebaseSettle`. An item opts in only when every repository it
   references does.
2. **Only before the verdict.** An `AutoRebaseReconciler` (WorkItems, generation changes) re-reviews when the item is a
   pinned source item (`externalRef`, `spec.upstream.revision != spec.revision`), not Done/Closed/Failed, no publication
   of it is in flight or was delivered, and no live Approval of it is approved. The decision is pure
   (`internal/autorebase.Decide`).
3. **The same path as the human.** It acts through the `autorebase.Rebaser` port, implemented by `restart.Rebaser`
   (`RebaseTo`), which shares the manual route's code: one optimistic-locked patch of `spec.revision` + `spec.restart`,
   refused while a publication is in flight, when the upstream moved again or — for the automatic re-review only —
   when a live Approval was approved after the decision (re-checked right before the patch, a human racing it). The
   publication and approval classification is a neutral package (`internal/itemstate`) shared by both. The engine's restart supersedes the open
   verdict Approval (M24).
4. **Debounce.** The head must be unchanged for the settle window (default 2m, the feedback watcher's, ADR-0164)
   measured from `spec.upstream.updatedAt` (the source's update time), falling back to `observedAt` only when the
   source reports none — a refresh stamps `observedAt` ("last checked") without the head moving, so it must not
   restart the window; the syncer keeps that M30 meaning. Until then the reconciler requeues. Freshness
   comes only from what sync/refresh recorded (no fetch here; ADR-0186/C31 unchanged).
5. **Once per head.** The restart id is `rebase-<sha[:12]>`; after the patch the item is at the head and the decision
   is a no-op.
6. **Observable.** `RestartRequest.reason` (optional) — the engine uses it as the item's message and in its `Restarted`
   event; the reconciler emits a Normal `AutoRebase` event "re-reviewing at <sha>: the pull request moved". The item
   detail's `autoRebase` lets the outdated banner say the factory re-reviews automatically.

## Amendment by ADR-0186

Decision 4's "freshness comes only from what sync/refresh recorded (no fetch here)" is superseded: the shared
`restart.Rebaser` now fetches the head from the source before re-pinning, so the automatic re-review does the same and
re-pins only if the fresh head still equals the one it decided (otherwise it refuses and re-decides). A failed fetch
(including a deleted Source or a source that no longer lists the item) emits a Warning `AutoRebaseFailed` event and
returns an error, so controller-runtime's rate-limited backoff applies instead of a fixed 10-second requeue. The rest
of this decision stands.

## Consequences

- A second writer of `WorkItem.spec` (besides humans and sync): the reconciler writes only `spec.revision`/`spec.restart`,
  the fields the human route writes, deterministically. Status stays the engine's.
- Before the verdict a review never decides on a stale head when the repository opts in; after it nothing changes.
