# ADR-0194: The Kanban board

- **Status:** Accepted
- **Date:** 2026-12-05
- **Builds on:** ADR-0105 (read-only console), ADR-0108 (Mantine console), ADR-0109 (browser acceptance tests),
  ADR-0130 (neon theme), ADR-0133 (live updates), ADR-0135 (needs a human), ADR-0190 (a readable console)

## Context

The items list (M41) reads well row by row, but it does not answer "what is the factory doing right now, and where am I
needed?" at a glance. A Kanban board does. A column per workflow phase does not scale: workflows have different
phases (`pr-review` has no Construction), and every new phase would widen the board. The design was settled on mockups
reviewed in the design discussion (not kept in the repository).

## Decision

### 1. A read-only board at `/board`

A navbar entry **Board** opens `/board`. The board is **read-only**: a card is a link to the item detail; there is no
drag and drop and no write route (rule 8: an item moves only through its workflow and its gates). The toolbar has a
search, a **Workflow** and a **Repository** select (neutral, `All` by default) and the existing **New item** button. There
is no grouping control (a swimlane seam, not built).

### 2. Five fixed status columns

The columns are a fixed set derived purely from `WorkItem.status.phase` (`ui/src/lib/board.ts`, unit-tested), so the
board's width never depends on a workflow:

```mermaid
flowchart LR
  Q["Queued<br/>New, Waiting"] --> R["Running<br/>Running"]
  R --> N["Needs you<br/>AwaitingApproval"]
  R --> B["Blocked / Failed<br/>Blocked, Failed"]
  R --> D["Done<br/>Done, Closed"]
```

Each column shows its count. Within a column cards are ordered by the UI API's stable order (newest first). The Done
column shows the newest 20 and links to the items list for the rest.

### 3. The entry

The **board and its columns** have no cards, borders or surfaces: a column is a header (name and count, no underline
colour) over a list on the page background. **Each entry is a quiet card** (subtle surface, hairline border, small
radius), stacked with a small gap and highlighted on hover (amended 2026-12-05: the "no cards" intent applies to the
board and columns, not the entries). An entry
shows the title (two lines max), the item name, a **neutral** workflow-phase label (when known), the current stage, the
repository and a relative time. State is carried by a small badge only where it needs attention — **Needs you** (pink),
**Blocked** (yellow), **Failed** (red) — with the item's message as a one-line reason (full text on hover). `Waiting`
shows a neutral "Waiting" label. Done/Closed entries are slightly faded. Colour means state; filters, columns and phase
labels stay neutral.

The UI API's item summary gains an optional `workflowPhase` (the phase of the item's current stage in its workflow's
`spec.phases`), read-only and derived; absent → the label is omitted.

### 4. Running items flow

Only a `Running` entry gets an effect: a thin vertical line at its left edge along which a short, soft cyan segment
flows slowly (a CSS gradient animation, one pass ≈ 2–4 s, a faint glow). Speed and glow are CSS variables, tuned later.
Under `prefers-reduced-motion: reduce` the animation is off and the line is a static faint cyan.

### 5. Live

The board uses the console's shared live control (ADR-0133): a change notice re-runs the server-side read
(`router.refresh`), so entries move between columns without a reload or polling.

### 6. Live state lives in the header (amends ADR-0133 §4)

The per-page **Live** toggle is removed from every page (board, items, item detail, resources). One live connection is
owned by the app shell: it follows the current page (narrowed to the item on an item page), re-runs the page's
server-side read on a change, and reconnects with backoff. The header's status badge shows its state — **Live**,
**Connecting**, **Paused** or **Offline** (the UI API unreachable) — and clicking the badge pauses or resumes live
updates for the session.

## Consequences

- No new write route, no new CRD; one optional, derived field on the read-only UI API's item summary.
- Proven in a real browser against the stub UI API (Playwright, ADR-0109) by AC-M43-1..8.
- Swimlanes (group by workflow/repository) and a bounded "Done since" window are seams, added when needed.
