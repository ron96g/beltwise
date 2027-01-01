# ADR-0141: Re-fetch an item's latest source state

- **Status:** Accepted
- **Date:** 2026-11-30
- **Amended by:** ADR-0186 (re-review at latest fetches the head first), ADR-0211 (automatic re-review at a moved head, opt-in)
- **Extends:** ADR-0104 §4 (source sync), ADR-0094 / ADR-0129 §3 (a pull request item is pinned at a revision),
  ADR-0133 (restart), ADR-0131 (the Sync button)

## Context

A `github-pr` item is pinned at the head the pull request had when it was synced (`spec.revision`), and by design a
re-sync never moves it — a running review must not change the code under it. But the pull request moves on (live:
`controlplane-pull-requests-887` pinned at `bbe4e71…`, head now `9d0cb19…`), and nothing told the human.

## Decision

1. **Observe, never move.** Every sync (the poller, the Sync button, and the per-item refresh) records what the source
   reports in `spec.upstream { revision, updatedAt, observedAt }` (typed; sync writes spec, rule 5) and never touches
   `spec.revision`. Title and description keep following the source on a re-sync, as before; `revision` is set only on
   create; `upstream` is rewritten when its revision or update time changed (a plain sync writes nothing otherwise, so
   polling makes no churn); a per-item refresh always stamps `observedAt`. A `github` issue has no revision: only its
   `updatedAt` is recorded.
2. **Per-item refresh.** `POST /api/v1/workitems/{name}/refresh` (UI listener, POST-only, narrow `ItemRefresher` port;
   adapter `source.UIRefresher` over `Syncer.Refresh`) re-fetches just that item through a new optional connector
   interface, `ItemGetter { Get(ctx, src, externalID) }` (implemented by `github` — `issues/{n}` — and `github-pr` —
   `pulls/{n}`), falling back to a full source sync for a connector without it. It answers `{revision, latest,
   changed}`; 404 unknown, 409 for an item with no source to refresh from (a manual item), 503 without the port.
3. **Re-review at latest is a separate, explicit route**, `POST /api/v1/workitems/{name}/rebase` (narrow `Rebaser` port,
   `restart.Rebaser`), not a restart flag: it changes *what* is reviewed (the pinned revision), which a restart never
   does, and it has its own preconditions. In one optimistic-locked spec patch it sets `spec.revision` to
   `spec.upstream.revision` and `spec.restart` (first stage), so the engine supersedes the old review (M24) exactly once.
   The item's Workspace has a stable name, so the engine **re-prepares** it: a Ready workspace whose `baseRef` differs
   from the item's revision is deleted (its finalizer removes the files) and recreated at the new revision; the restart
   recomputes the candidate commit from live runs only — none after a first-stage restart — so every new run starts
   from the new head, not the old candidate (ADR-0127). It is refused (409) while a publication of the item
   (`publish-*` outbox message) is pending or being delivered — an approved review of the old revision is posted first,
   never silently dropped or attached to code it did not read — when the item is already at the latest revision, and
   when there is no upstream revision.
4. **UI.** The item header has a **Refresh from source** icon button with the last-checked time; when
   `upstream.revision ≠ revision` a banner says "The pull request has new commits (bbe4e71 → 9d0cb19, updated 14:01)"
   with a link to GitHub's compare view and a **Re-review at latest** button behind a confirm that explains the current
   review is superseded. The items list shows an **outdated** badge. Live updates (SSE) re-render as usual. The proxy's
   POST allow-list gains exactly `workitems/{name}/refresh` and `workitems/{name}/rebase`.

## Consequences

- A human sees when a reviewed pull request moved on and decides whether to review it again; nothing moves by itself.
- The re-review replaces the code state and the history is kept (superseded), as for any restart.

## Alternatives considered

- **Move the revision on sync.** Rejected: it would change the code under a running review (ADR-0094).
- **A restart with `revision: latest`.** Rejected: a restart re-enters a stage of the same review; re-pinning is a
  different decision with its own preconditions (a pending publication).
- **A revision-suffixed Workspace name.** Rejected: it orphans the old workspace and renames live items' workspaces;
  re-preparing the stable one keeps one workspace per (item, repository).
