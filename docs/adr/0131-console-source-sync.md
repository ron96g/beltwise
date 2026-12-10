# ADR-0131: The console's Sync button

- **Status:** Accepted
- **Date:** 2026-11-30
- **Extends:** ADR-0104 (the outbox and source sync), ADR-0105 (the read-only dashboard), ADR-0109 (the server-side
  read seam), ADR-0123 (the console's write route), ADR-0130 (the console's write routes and the neon theme)
- **Inherited from:** the v1 reference implementation (`../software-factory`)

## Context

The factory imports work from external systems with a **source sync**: the `source.Syncer` (ADR-0104 §4) fetches a
`Source`'s items through its registered connector and reconciles them into `WorkItem`s (idempotent, deterministic
names). In v2 the sync is reachable **only** from the off-by-default poller (`--sync-interval 0`); there is no way to
trigger it on demand.

v1's console offered it: `web/src/app/page.tsx` has a **Sync** `Menu` (a button labelled "Sync") that lists the
**syncable** sources (`sources.filter(s => s.spec.type !== "manual" && s.spec.type !== "internal")`); each item `POST`s
`/api/sources/{name}/sync` and shows a notification `"{name}: {created} new, {updated} updated"`. The console's
resource browser (ADR-0130 §2) already lists the `Source` CRs, so the menu's data is available read-only; what is
missing is the trigger and the button.

## Decision

### 1. A sync route on the UI API, behind a narrow port

The UI listener (ADR-0105 §1) gains `POST /api/v1/sources/{name}/sync`. The `Handler` depends on a **new, narrow port**
(ISP, AGENTS.md rule 1):

```go
type SyncTrigger interface {
    Sync(ctx context.Context, name string) (created, updated int, err error)
}
```

`*source.Syncer` satisfies it as-is; the handler never sees the resolver, the connector registry or the client
(ports & adapters, rule 3). The syncer is constructed in the **composition root only** (`cmd/main.go`) and passed to the
`Handler`. When the port is nil the route is **unavailable** (503); an unknown source, or a source whose type has no
registered fetcher, is a **4xx** carrying the syncer's message; success returns `{"created":N,"updated":M}`. A non-POST
on the path is **405**.

### 2. It is the console's third write route

The route **pulls items from a configured `Source` into new `WorkItem`s** — the same class of action as the New item
route (ADR-0130 §3): it writes new resources, it never approves, decides, answers a gate, publishes or moves an existing
item (rule 8). Like the feedback (ADR-0123 §3) and New item routes it lives on the **UI listener only** and never on the
runtime-facing services listener (SEC-15/16). The syncer is the anti-corruption layer (ADR-0104 §4), so the route adds
no vendor shape and no authority: a connector still never creates a resource, and the console still cannot bypass a
gate.

### 3. The console button ports v1's Sync menu

The items page gains a **Sync** button (`IconCloudDownload`) that opens a `Menu` of the **syncable** sources — read
through the existing resource browser (`GET /api/v1/resources/sources`, ADR-0130 §2), filtering out the `manual` and
`internal` types exactly as v1 does. Clicking a source `POST`s through the console's same-origin write seam
(`/api/ui/api/v1/sources/{name}/sync`, ADR-0109 §3) and shows a Mantine notification `"{name}: {created} new, {updated}
updated"` (or the control plane's error). The same-origin proxy's POST allow-list gains **exactly** this path (length 5,
`path[3]` any source name, `path[4] === "sync"`), kept as tight as the feedback and workitem routes, so the proxy can
never become a decide/approve back door. The theme (ADR-0130 §4) is unchanged.

### 4. Scope

This increment adds **no authority** beyond triggering a configured, registered source's sync: no approve/decide/answer
route, no status write, no publication. It reuses the existing `source.Syncer` and connector registry; no new connector,
resource kind or schema field is introduced. GET-only routes are unchanged.

## Consequences

- The operator can import a source's items on demand from the console, matching v1, instead of waiting for (or
  enabling) the poller.
- The trigger is a **narrow port** on the handler, so the UI package keeps no dependency on `internal/source` and the
  wiring stays in the composition root (rules 1/3).
- The sync stays **idempotent** (deterministic WorkItem names, ADR-0104 §4), so a repeated click creates no duplicate —
  the button is safe to press.
- The console's write surface grows by one path, still on the UI listener only, still spec-only in effect (rule 8).

## Alternatives considered

- **Expose the concrete `source.Syncer` on the handler.** Rejected: rule 1/ISP — the handler needs one behaviour, not
  the syncer's fields, the resolver or the registry.
- **A dedicated sync API on the runtime-facing listener.** Rejected: SEC-15/16 — the runtime-facing listener serves the
  data plane, never a console action.
- **Always run the poller.** Rejected: the poller is off by default so dev and tests make no network calls (ADR-0104
  §6); an explicit, operator-triggered sync is the right shape for a console button.
- **List the sources from a new route.** Rejected: the resource browser already exposes the `Source` CRs read-only
  (ADR-0130 §2); the menu filters them client-side as v1 did.
