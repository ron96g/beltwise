# ADR-0186: Re-review at latest fetches the head first

- **Status:** Accepted
- **Date:** 2026-12-03
- **Amends:** ADR-0141 §3 (re-review at latest re-pins at the stored `spec.upstream.revision`); ADR-0211 §4 (the
  automatic re-review now shares the fetch; freshness no longer comes only from sync/refresh)
- **Builds on:** ADR-0141 §1/§2 (observe, never move; per-item refresh), ADR-0133 (restart), ADR-0175 (the signal
  follows the item's intent), ADR-0163 (forge neutrality, rule 24), rules 5, 8

## Context

**Re-review at latest** (`POST /api/v1/workitems/{name}/rebase`, `restart.Rebaser`) copies `spec.upstream.revision`
into `spec.revision` and requests a first-stage restart in the same patch. It does not contact the forge, so the head
it re-pins to is only as fresh as the last sync or per-item refresh.

When a pull request receives more pushes after that observation, the outdated banner is shown (correctly), but the button
re-pins to the observed head, which is already stale. The restarted review runs against code that is behind the
forge and reports files the author has since changed. The human has to run **Refresh from source**, see the banner
again and click the button a second time (live: `controlplane-pull-requests-887`, 2026-12-03).

The button's name promises "the latest". Using a remembered value breaks that promise silently.

## Decision

1. **Fetch, then re-pin, in one action.** `Rebase` refreshes the item from its source before re-pinning. It calls
   the same per-item refresh as the **Refresh from source** button (`Syncer.Refresh`: the connector's `ItemGetter`,
   else the source's items for that item), so `spec.upstream` records what the forge reports *now*. The refresh
   returns the WorkItem it wrote (with its current `resourceVersion`), and the `Rebaser` re-pins at its fresh
   `spec.upstream.revision` from that object — never through a fresh cached read, which may lag behind the write and
   turn a valid re-pin into a false conflict or a false "already at the latest revision". The `Rebaser` depends on a
   narrow port for the refresh (ISP), wired in the composition root; it does not depend on `*source.Syncer`.
   Without an `ItemGetter`, a source that does not list the item fails closed instead of leaving the stored
   upstream revision to be re-pinned.
2. **Order of the preconditions.** The precondition checks are ordered so that a refused request changes nothing.
   1. Unknown item → 404. No source to refresh from (a manual item) → 409, as before.
   2. A publication of the current review in flight → 409, **before** any fetch, so a refused request never writes.
   3. Refresh. A failed fetch → refused, with the connector's readable error (502 for a forge error, 503 without
      the port); a Kubernetes write conflict from the refresh is 409 and an item that disappeared mid-request is 404
      (a per-item refresh is update-only and never recreates it), never a forge error. A source that cannot be
      resolved (a deleted `Source`) or no longer lists the item is a 502 upstream failure with the source's message,
      never a missing WorkItem. There is **no fallback** to the stored value, because that fallback is the bug.
   4. Fresh head equals the pinned revision → 409 "already at the latest revision" (the refresh has still recorded
      `observedAt`, so the header's "last checked" moves and the banner disappears).
   5. Re-pin and restart in one optimistic-locked patch. A conflict → 409 "reload and retry", as before.
3. **The response names what was fetched.** `{from, to, restart}` is unchanged. `to` is the freshly fetched head, and
   the console's notification shows it, so a human can compare it with the forge.
4. **Every caller gets it.** The fix is server-side, so the console button, Rivet's confirmed action (ADR-0142) and any
   later caller (e.g. the MCP server, ADR-0169, which has no write tools) behave the same. The console needs no
   change beyond showing the error text of a failed fetch. This supersedes ADR-0211 §4's "no fetch here": the
   automatic re-review shares the same refresh through `RebaseTo` (refusing when the source moved on again), emits a
   Warning event and returns an error so the manager's rate-limited backoff retries a failed fetch without polling the
   forge every 10 seconds.

## Consequences

- The button does what it says: the restarted review starts from the head the forge has at the moment of the click.
  A push that lands after the fetch is a new observation; the banner shows it at the next refresh or sync.
- **Latency.** The click now waits for one forge call (`pulls/{n}` / the MR endpoint). For a connector without an
  `ItemGetter` it waits for a source fetch. Today every forge connector that can be re-pinned (`github-pr`,
  `gitlab-mr`) has a getter, so the full-sync path applies only to sources that have no revision to re-pin to.
- **Availability.** A forge outage or an expired token now refuses the re-pin instead of re-pinning to a stale head.
  This fails closed, which is intended.
- **Rate limits.** One extra API call per click, which is negligible.
- **The refresh writes the item.** Title and description follow the source (ADR-0141 §1). If they changed, the
  WorkItem controller creates a new `signal` version (ADR-0175), and the restarted review reads it. This is the desired
  outcome: the re-review sees the current intent as well as the current code. The refresh is a separate write before
  the re-pin patch, so the re-pin re-reads the item and its optimistic lock still protects against a concurrent change.
- **A refused re-pin may still have refreshed.** If the item turns out to be already at the latest revision, or the
  re-pin patch conflicts, `spec.upstream` has still been updated. A refresh is always safe (it never moves
  `spec.revision`).
- Forge-neutral (rule 24): the refresh goes through the connector registry; no forge is named in `restart`.

## Alternatives considered

- **Have the console call refresh before rebase.** Rejected: it fixes only one caller (not Rivet). It also leaves a
  window between two requests and keeps the server's contract surprising.
- **Rename the button to "Re-review at last observed head".** Rejected: it is honest, but nobody wants that behaviour.
- **Let the poller refresh more often.** Rejected: a shorter interval makes the gap smaller but does not close it, and it
  costs API quota for every item all the time.
- **Fall back to the stored upstream when the fetch fails.** Rejected: it brings back the stale re-pin, silently.
