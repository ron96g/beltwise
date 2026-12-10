# ADR-0112: Port v1's item view (read-only)

- **Status:** Accepted
- **Amended by:** ADR-0210 (Mermaid labels are laid out in their display context)
- **Date:** 2026-11-28
- **Extends:** ADR-0105 (read-only dashboard), ADR-0106/0108 (the console), ADR-0109 (browser acceptance)
- **Inherited from:** the v1 reference implementation (`../software-factory`)

## Context

The console's item view is deliberately thin (M6/M7/M9): it shows the phase, the workflow steps, child panels
and a plain transcript. v1's item view is far richer and largely **presentational**, so most of it can be **extracted
and reshaped** into v2 (AGENTS.md rule 20; "v1 is a read-only reference"). A survey of `web/src/ui/` split v1's
components into portable-presentational, feature-coupled (planning, checks evidence, recovery, retrospectives,
knowledge, issue proposals, metrics, notifications, publication, write actions) and v1-only infrastructure (store,
SSE, shell, theme — v2 already has equivalents).

## Decision

### 1. Port the portable, read-only item-view components

M13 extracts and reshapes these v1 components into the v2 console, re-pointed at the v2 read-only UI API:

- **`MarkdownView`** (`web/src/ui/markdown.tsx`) — CommonMark + GFM (tables, code) with Mermaid, so descriptions,
  context and artifact bodies render as prose, not raw text. A ```mermaid block renders as a diagram (an SVG, asserted
  in the browser suite), not raw code.
- **Badges + relative time** (`badges.tsx`: `PhaseBadge`, `timeAgo`) and the **item header** (title, phase, source /
  external reference, created time).
- **The item-page layout** (`app/items/[name]/page.tsx`), **reshaped, not copied**: v1's page grew crowded, so v2
  keeps it clean and **phase-centric**. A **top row of the workflow's phases** (clickable, each with its status); selecting
  a phase **switches the view to that phase** — including a **completed** phase while the item is active in another — and
  shows that phase's **one main artifact** (its primary run result, or its check evidence) as prose, with a minimal
  status. No wall of panels. The transcript and run details stay accessible but secondary.
- **`stage-state`** (`stage-state.ts`) — the **pure** derivation of a stage's status/steps, ported as a unit-tested
  module (adapted to the v2 API); the phase row and the "now in stage" line are derived from it and a sibling pure
  `phase` module.

The run list and the transcript **reuse the console's existing components** (the child-kind panels and the
observed/reported transcript viewer) behind a **Details** disclosure: the phase view is the centrepiece, and a wall of
panels (v1's `run-list`, `run-inspector`, `item-panels`) is deliberately not ported. Feature-coupled panels and the
region/capability registry seam stay out until a feature needs them.

### 2. Extend the read-only UI API for the ported views

The v2 UI API gains **read-only** fields the ported components read (it stays GET-only and namespace-scoped):
item `description`, `context`, `externalRef`, `sourceRef`, `repositoryRefs`, `createdAt`, `lastOutcome`; the workflow's
**phases** (each with its name and ordered stages, alongside the flat stage list) so the phase row can group by phase;
run `agentRef`, `result` (summary/outcome/questions) and `createdAt`; check evidence (`result`, `exitCode`, `log`); outbox
`lastError` and `result`. Fields v2 cannot supply yet (artifacts, events, source history, run provenance/timestamps,
transcript author/meta) are **deferred** with the features that produce them; the components degrade gracefully without
them.

### 3. Feature-coupled v1 panels are not ported here

Planning/Units, the checks evidence panel, recovery, retrospectives, knowledge, issue proposals, metrics,
notifications, publication and every write action stay out: each lands **with its feature** (and its own API). M13 is a
presentation port; it adds no authority (rule 8) and no provider key (rule 17).

### 4. The port is extraction, not a copy

v1's components are coupled to v1's core (its store, controllers, `useLive` SSE `/api/*`, and KRM types). The v2 port
re-types their props to the v2 UI API shapes and re-styles them with Mantine (ADR-0108); v1's `globals.css` markdown
classes are carried as the console's own. Provenance is recorded in the commit messages ("extracted from v1 …").

## Consequences

- The item view reads like v1 **without v1's clutter**: a clickable phase row, one main artifact per phase as prose, a
  clear "now in stage" line, and the run/transcript details behind a **Details** disclosure.
- One read seam is preserved (ADR-0105/0109): the browser reads the v2 UI API only.
- The **Details** disclosure reuses the console's existing child-kind panels and observed/reported transcript viewer, so a
  later feature increment adds its panel there (or its own route) without reworking the phase view. v1's
  `item-panels.tsx` region/capability registry seam is **not** ported (there is no feature panel to register yet).

## Alternatives considered

- **Copy v1's item page wholesale.** Rejected: it is coupled to v1's store/SSE and 50+ write endpoints.
- **Port the feature panels now.** Rejected: they need features (and APIs) v2 does not have.
- **Keep the thin view.** Rejected: the operator wants v1's readability now.
