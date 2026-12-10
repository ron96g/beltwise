# ADR-0106: The dashboard increment

- **Status:** Accepted
- **Date:** 2026-11-28
- **Extends:** ADR-0105 (a read-only dashboard), ADR-0099 (two-plane architecture)
- **Supersedes:** nothing

## Context

M6 shipped the **thinnest** dashboard that makes the MVP demonstrable: an items list, an item detail and a transcript
viewer, rendered as plain HTML with a small stylesheet. It proves the loop but it is not a product UI — no navigation,
little structure in the detail, no way to pick a run, no refresh, and no real visual design. This increment makes it a
real read-only console. The plan change (a new post-MVP item) is recorded here and in `AGENTS.md` §4 (rule 5).

## Decision

### 1. Scope: a console, still read-only

M7 delivers, on top of the existing read-only UI API (ADR-0105):

- an **app shell** (brand + navigation) wrapping every page;
- an **items list** with search/filter, phase badges, evidence and an empty state;
- an **item detail** with a **panel per child kind** (`AgentRun`, `CheckRun`, `Workspace`, `Approval`, `Clarification`,
  `OutboxMessage`), each child showing its status and the run links that open a transcript;
- a **transcript viewer** with a run selector, observed and reported kept visually distinct (ADR-0080 §8), and role
  labels;
- **auto-refresh** so a moving item is visible without a manual reload.

It stays a **window, not a control surface**: no write, approve, answer or decide route or control (rule 8, ADR-0105).

### 2. Styling: Tailwind CSS, components stay pure

The dashboard is styled with **Tailwind CSS** (utility classes; no runtime theming context), so the presentational
components remain **pure functions of their props** and render in tests without a browser. Design tokens cover a
light and a dark theme.

**Superseded in part by ADR-0109**: the console's criteria are proven in a real browser; the render-only proof of the
pure components is now a unit test, not the acceptance proof.

### 3. The UI API may grow read-only fields

The UI API may gain **read-only** fields the console needs (e.g. `createdAt`/`updatedAt` on a summary). It stays GET-only
and namespace-scoped; no write route is added.

### 4. Deferred (seams, not decisions)

Write actions (approve/answer), auth and a `Principal`, real-time push (SSE/websockets), charts/metrics, and a
planning/retrospective/knowledge UI are **deferred**. M7 is presentation, not new authority.

## Consequences

- The factory becomes pleasant to watch: an item's stage, evidence, children and transcript are legible at a glance.
- The UI keeps **no authority** and one read seam (ADR-0105), so wrapping it with auth later is unchanged.
- Tailwind adds a build step but no runtime context, so the pure-component acceptance tests keep working.

## Alternatives considered

- **A component library (Mantine, as in v1).** Deferred: it needs a provider context that complicates the
  pure-component tests, and utility CSS gives the same jump with less coupling.
- **More hand-rolled CSS only.** Rejected: slower to a good result and harder to keep consistent.
- **Live push (SSE/websockets).** Deferred: polling is enough for the increment.
- **Write actions in the UI.** Rejected: rule 8 — approvals and answers are durable resources a human edits, and that is
  a separate, later decision.
