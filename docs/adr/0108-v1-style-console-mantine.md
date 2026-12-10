# ADR-0108: The v1-style console (Mantine)

- **Status:** Accepted
- **Date:** 2026-11-28
- **Extends:** ADR-0105 (read-only dashboard), ADR-0107 (the in-site assistant)
- **Supersedes:** ADR-0106 §2 (the dashboard's Tailwind styling)

## Context

ADR-0106 styled the console with Tailwind utilities. The operator prefers the **v1 look** and its component library:
v1 uses **Mantine v9** + `@tabler/icons-react`, an `AppShell` with a **side navbar** and a header whose **status sits in
the upper right**, a **light/dark** color scheme persisted in a cookie, and a work-item page that shows the item's
**workflow steps** with their status. This increment adopts that, so the two generations look and feel the same.

## Decision

### 1. Mantine replaces Tailwind

The console uses **Mantine v9** (`@mantine/core`, `@mantine/hooks`, `@mantine/notifications`, `@mantine/charts`) and
`@tabler/icons-react` for styling and components. Tailwind is removed (this supersedes ADR-0106 §2). The presentational
components stay **pure** (props in); they render inside a `MantineProvider`, which the acceptance tests wrap them in.

### 2. An `AppShell`: side navbar + header status

A Mantine `AppShell` frames every page:

- a **side `Navbar`** of sectioned `NavLink`s with icons and counts (Work, Definitions, Integrations — the sections v2
  has today);
- a **header** with the brand on the left and the **status in the upper right** — the console's health/live indicator —
  plus the **light/dark toggle**;
- `AppShell.Main` for the page.

### 3. The color scheme is cookie-persisted (no flash)

The scheme lives in a cookie so the server renders the right one on `<html data-mantine-color-scheme>`, exactly as v1
does: a `MantineProvider` with a cookie-backed `colorSchemeManager`, no inline script and no flash.

### 4. The item detail shows the workflow steps

The item page renders the item's **workflow stages in order** as a stepper, each stage marked **done / active /
upcoming** (derived from the item's `phase` and current `stage`), with the item's phase and stage in the header and the
existing child panels below. The UI API gains a **read-only** `workflow` field on the item detail: the ordered stage
names from the item's `Workflow` (so the console renders the steps without reading the cluster itself).

### 5. The M7 views and the M8 assistant are re-styled, not re-scoped

The items list, item detail, transcript viewer and the floating assistant keep their behaviour and their acceptance
criteria; they are re-styled with Mantine. The assistant stays read-only-of-gates (ADR-0107 §5).

**Superseded in part by ADR-0109**: the console's criteria are proven in a real browser; the render-only proof of the
pure components is now a unit test, not the acceptance proof.

### 6. Deferred (seams, not decisions)

Charts/metrics views, the v1 resource-browser pages (definitions, integrations), and write actions are **deferred**.
M9 is a re-skin plus the workflow-steps view, not new authority.

## Consequences

- The console matches v1, and reuses a maintained component library instead of bespoke CSS.
- Mantine requires a provider at render time, so the UI acceptance tests render inside `MantineProvider`; the pure
  components keep taking plain props.
- The item detail becomes legible at a glance (which stage is done, which is active), which is the point of the console.
- assistant-ui's `Thread` ships its own component styles; it is re-skinned with **inline styles** as a self-contained
  widget inside the Mantine-styled floating panel (the panel chrome around it is Mantine), so the thread's styling is
  not coupled to the console's theme (§5).

## Alternatives considered

- **Keep Tailwind (ADR-0106).** Rejected: the operator prefers v1's Mantine look.
- **Hand-roll components.** Rejected: v1 already establishes the look; Mantine is the maintained source.
- **Read the `Workflow` in the browser.** Rejected: the UI keeps one read seam (the UI API); the API exposes the stages.
