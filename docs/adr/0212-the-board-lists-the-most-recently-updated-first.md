# ADR-0212: The board lists the most recently updated items first

- **Status:** Accepted
- **Date:** 2026-12-09
- **Amends:** ADR-0194 §2 (the board's order and the Done cap)

## Context

The board kept the UI API's newest-created-first order, so an old item that just moved (a gate approved, a run
failed) sat below quiet newer ones. What a reader wants on top is what changed recently.

## Decision

1. The WorkItem controller records `status.lastActivityAt` (a `metav1.Time`) whenever it writes a status whose
   phase, stage, round or message differs from the status it read; bookkeeping writes (`observedGeneration`,
   `restartHandled`, feedback, seen marks, fan-out families) and every spec write leave it alone. The pull request
   feedback and review follow-up watchers report the same message on every quiet poll, so a poll never moves it. The
   UI API's item summary exposes it as `updatedAt` (RFC 3339), falling back to the creation time; existing items
   carry no value until their next real change.
2. Each board column is ordered by `updatedAt` (else `createdAt`) descending, ties by name; the Done cap keeps the 20
   most recently updated.
3. A **Sort** select in the board toolbar offers "Recently updated" (default) and "Newest" (created), kept in `?sort=`
   like the item detail's `?tab=`. An entry's time reads "updated … ago" under the default, with the creation time in
   its tooltip.
4. Live updates re-run the page's read, so the columns re-sort from the fresh items.

## Consequences

- An item's place on the board follows its activity; a re-sync alone never moves it.
- Times have one-second resolution; ties fall back to the name, so the order is stable.
- The items list keeps its newest-created order (ADR-0130 §1).

## Amendment (2026-12-09): an explicit status field, not `managedFields`

The first version derived `updatedAt` from the newest status-subresource `managedFields` time. It was replaced by
`status.lastActivityAt` before release because (a) `managedFields` are server bookkeeping a cache transform may strip
(a common memory optimisation) — the board would silently fall back to creation order; (b) every status write counted,
including bookkeeping that is not activity a reader cares about; (c) rule 5: the controller owns `status`, so the
meaningful time is the controller's own record, written where it decides, not inferred from the API server's field
manager. A status message must therefore be stable across polls (no countdown, no check time) unless its change is
meant to count as activity.
