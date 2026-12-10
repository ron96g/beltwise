# ADR-0130: The console, continued — a stable order, a resource browser, a New item button and a neon theme

- **Status:** Accepted
- **Date:** 2026-11-29
- **Extends:** ADR-0105 (read-only dashboard), ADR-0108 (the v1-style console), ADR-0109 (browser acceptance), ADR-0112
  (the item view), ADR-0123 (the console's write route)
- **Supersedes:** ADR-0108 §1's neutral indigo styling and §2's single-entry navigation, in part; and the AC-M9-2
  statement that the default colour scheme is **light**

## Context

The console (M6–M20) is a read-only window: an items list, a phase-centric item detail, a stage drawer and a run
inspector. Four operator requests remain, each a gap against the v1 reference:

1. **The work-item order is not stable.** The UI API returned the API server's list order, which is a **cache map walk**
   — unspecified — so a polling console reshuffled its rows on every refresh. The operator sees the list "change
   randomly".
2. **The navbar has a single entry.** v1's `web/src/ui/navbar.tsx` lists a **sectioned entry per kind** (Work /
   Definitions / Integrations) with a Tabler icon and a live count badge, and `web/src/app/resources/[plural]/…`
   browses every CRD read-only (a list, then a detail with the body/prompt and YAML). v2 shows only "Work items".
3. **There is no way to create an item.** v1's `web/src/app/page.tsx` offers a **New item** button and a `NewItemModal`
   (Title, Description, Context, a Workflow `Select`, a Repositories `MultiSelect`), backed by
   `newItemOptions`/`createWorkItem`; v2's console is read-only, so a human can only create items with `kubectl`.
4. **The theme is low-contrast.** ADR-0108 §1 ported v1's neutral indigo theme. The operator wants **more contrast and
   neon colours**.

## Decision

### 1. Every list the console renders is a deterministic total order

The UI API sorts before it projects: **work items newest-first**, and an **item's children chronological** (oldest
first), each by **creation time then name** — a total order, so ties are stable and a refresh never reshuffles rows.
The ordering is one pure helper (`internal/ui/order.go`) applied by every list route. The same helper orders the
resource-browser lists (§2).

### 2. The navbar gains an entry per kind, backed by a read-only resource browser

The console mirrors v1's shape, reshaped to v2's kinds:

- **A browsable-kind registry** (rule 4 — a registry, not a `switch`) declares one entry per v2 CRD: its `kind`, its
  `plural`, its `scope` (`runtime` | `definition` | `integration`) and how to read it.
- **Read-only routes** on the UI listener (GET-only, namespace-scoped, rule 9): `GET /api/v1/resources` (the kinds and
  their counts), `GET /api/v1/resources/{plural}` (a kind's list, sorted by §1) and
  `GET /api/v1/resources/{plural}/{name}` (one resource). The resource is returned as an **unstructured** object read
  through the controller-runtime client (so one route serves every kind without a type switch), with
  `metadata.managedFields` stripped. A non-GET is **405** and an unknown plural/name is **404**, like the other console
  routes.
- **Never a secret value** (rule 16): resources hold only `secretRef: { name }`; the browser reads resources, never a
  `Secret`, and adds nothing that would.
- The console's `AppShell` navbar lists the sections (Work / Definitions / Integrations) with a Tabler icon and a live
  count badge per entry; a kind's list links a `WorkItem` row to `/items/{name}` and every other row to its detail; the
  detail shows the resource's YAML and, for an `Agent`/`Skill`, its authored body (`spec.prompt` / `spec.instructions`).
  The browser reads through the console's existing **server-side read seam** (ADR-0109 §3) and navigates client-side
  (`next/link`, ADR-0111), with the same auto-refresh the other pages use.

### 3. A New item button creates a `WorkItem` spec

The console gains a **New item** button and modal on the items page (Title required; Description; Context; a Workflow
`Select`; a Repositories `MultiSelect`), and `/?new=<workflow>` preselects a workflow. It is the console's **second
write route**, on the **UI listener only** (never the runtime-facing one — SEC-15/16, like the feedback POST of
ADR-0123 §3):

- `GET /api/v1/new-item-options` — the offered workflows (**excluding** ones labelled `factory.ai-dlc.io/internal:
  "true"`), the repositories, and the defaults from the `manual` `Source`'s `spec.defaults`.
- `POST /api/v1/workitems` — creates a **`WorkItem` spec only** (rule 5: humans write `spec`; the route never writes
  `status`, never approves, decides or moves an item — rule 8). It sets `title`, `description`, `context`,
  `workflowRef`, `repositoryRefs`, `sourceRef: { name: manual }` and an optional `revision`, under a generated
  **DNS-safe name** derived from the title plus a short suffix. It validates: title required; the workflow must be an
  offered (non-internal) one; every repository must exist. Bad input is **400** with a message; a non-POST is **405**.
  The `revision` field is accepted (a `pr-review` item pins one, ADR-0129 §3).

### 4. A high-contrast neon theme, dark by default

The theme (`ui/src/lib/theme.ts`, `ui/src/app/globals.css`) is reworked at the **theme level** so every component
follows: a **near-black dark palette** (Mantine's `dark` tuple overridden to `#0a0a12`–`#14141f` surfaces with crisp
light text) and **neon colour tuples** registered in the theme — neon **cyan** (primary, ~`#00f0ff`), magenta, lime,
electric yellow, hot red and violet. The semantic tones map onto them (`info`→cyan, `success`→lime, `warning`→yellow,
`danger`→hot red, `neutral`→a visible grey): `Badge.tsx` `TONE_COLOR`, `PhaseBadge.tsx`, `ItemPanels.tsx`'s unit
colours and the remaining `indigo` usages.

**Dark becomes the default scheme** (`color-scheme.ts` `resolveScheme` falls back to `dark`); the light/dark toggle
stays, and **light is a high-contrast variant too** (white surfaces, near-black text, the neon colours darkened enough
to pass contrast on white). Contrast is raised at the theme level: stronger card/paper borders with a subtle neon edge
in dark, bold headings, an active nav link lit with a neon accent and a tasteful glow, readable badges, crisp
monospace. This **supersedes ADR-0108 §1's neutral indigo styling**, and the AC-M9-2 statement that the default scheme
is light (the toggle's persistence is unchanged).

### 5. Scope

This increment adds no authority beyond §3's spec-only create: no approve/decide/answer route, no status write, no
publication. The resource browser is read-only. The browser stays behind the server-side read seam.

## Consequences

- The items list is stable across refreshes (a polling console no longer reshuffles), and every kind is browsable from
  the navbar with a live count — the console reaches v1's coverage.
- A human can create an item from the console; it is a **resource** (auditable, namespaced) created spec-only, so it
  cannot bypass a gate (rule 8).
- The console is legible in a dark, high-contrast neon theme by default, with a readable light variant.
- The resource browser reads resources as **unstructured** objects: one route per kind, no per-kind projection, and no
  risk of leaking a field the console should not show (it shows what the API server returns minus `managedFields`).

## Alternatives considered

- **Sort in the browser.** Rejected: the API is the source of truth and the order must be stable for every consumer;
  the console already treats the API's order as authoritative.
- **A typed projection per kind.** Rejected: it is a `switch` over kinds (rule 4) and a maintenance burden; the
  unstructured read is one registry entry per kind.
- **A per-kind nav component.** Rejected: a registry (rule 4) drives the nav and the routes from one list.
- **Keep the neutral theme.** Rejected: the operator wants contrast and neon; doing it per-component would leak the
  palette everywhere instead of in the theme.
