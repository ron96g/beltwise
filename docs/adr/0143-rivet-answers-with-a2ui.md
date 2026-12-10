# ADR-0143: Rivet answers with the console's own components (A2UI)

- **Status:** Proposed
- **Date:** 2026-11-30
- **Builds on:** ADR-0142 (Rivet: page context, read tools, action tools with confirm cards), ADR-0137/0139 (the
  artifact renderer registry, DecisionsView), ADR-0107 (assistant-ui, the chat loop behind the model proxy)

## Context

Rivet answers in text. With ADR-0142 it reads everything the console shows, and its replies render as Markdown — but
a question like "what does item 887 wait for?" or "show me the plan's open decisions" is answered best with the
**console's own components** (an item card, the stage list, the DecisionsView, an approval with its criteria), not a
paragraph describing them. ADR-0142's confirm cards are already one hand-built generative component.

[A2UI](https://a2ui.org) (Apache-2.0, v1.0) is a generative-UI protocol for exactly this: the agent describes UI as a
stream of declarative JSON messages (`createSurface`, `updateComponents`, `updateDataModel`) that the client renders
with **its own registered components** from a **catalog**; the agent can only place components the catalog declares
(each with a JSON Schema), never code, and a user's tap comes back as an `action` message. Official TypeScript
packages cover both sides: `@a2ui/agent` (generates an A2UI skill — prompt + grammar — from the catalog and compiles and
validates the model's output, e.g. the compact *Express* format, into wire messages) and `@a2ui/react` (renders
surfaces in React; `@a2ui/web_core` holds the shared Basic Catalog).

## Decision

### 1. Rivet may answer with an A2UI surface

In addition to Markdown, a Rivet reply may contain an **A2UI surface**. The chat route (Next, ADR-0107 §2) configures
`@a2ui/agent` with the console's catalog, adds the generated A2UI skill to Rivet's instructions, compiles and
**validates** the model's A2UI output against the catalog (invalid output is fed back to the model to repair, the same
repair loop as `publish_artifact`, ADR-0113), and streams the resulting wire messages to the thread as a message part.
The thread renders the part with `@a2ui/react` through the part-renderer registry M31 introduces. Text and surfaces mix
in one reply.

### 2. The catalog is the console, and only the console

The catalog (`ui/src/a2ui/catalog.json`, plus the registration of each component's React implementation) contains:

- a minimal **basic** set (Text with Markdown via `@a2ui/markdown-it`, Column, Row, Card, Badge, Button, Divider),
  styled through the console's Mantine theme (ADR-0130) so surfaces look native;
- **console components bound to factory data by reference**, not by value: `WorkItemCard {item}`, `StageList {item,
  phase?}`, `ArtifactView {artifact}` (the M26 renderer registry), `DecisionsView {item, clarification?}` (M28),
  `ApprovalSummary {approval}`, `RunSummary {run}`, `UnitsTable {item}`, `ResourceView {kind, name}`, `Link {to}` (an
  internal console route).

Reference props mean the component fetches its data itself through the console's server-side read seam (ADR-0109), so
the model never has to copy (or can misquote) factory data into the surface, and the surface stays live with the change
stream (ADR-0133). The catalog is versioned (`catalogId` with a version) and validated in CI against the A2UI v1.0
schemas.

### 3. Actions from a surface are the confirm path, never a shortcut

A surface `Button`'s `action` (an A2UI `action` message) is routed to the **same human-in-the-loop path** as ADR-0142
§4: an action names one registered console action (`restart_item`, `decide_approval`, `answer_decisions`, …) with its
arguments, and the click **is** the human's confirm only when the surface renders the action's full effect (the
component shows what will happen, e.g. DecisionsView in answer mode, an ApprovalSummary with criteria and both routes);
otherwise the click opens the ADR-0142 confirm card. The action then calls the same UI-listener route a console button
calls. No surface action reaches anything else; unknown actions are rejected client-side and logged.

### 4. Safety

- The model emits only declarative, schema-validated JSON for catalog components — no HTML, no script, no URLs outside
  `Link` (internal routes) and the catalog's explicit external-link prop (rendered with `rel="noopener noreferrer"`).
- Surfaces cannot write factory state except through §3; data comes by reference through the read seam.
- Surface messages are part of the chat turn and are recorded with Rivet's tool calls (ADR-0142 §7).

### 5. Not now

- A2UI over MCP/A2A to external agents (the A2UI A2A extension) — the factory's agents report through artifacts.
- Server-side Go A2UI (community SDKs only); the chat loop is TypeScript, so the official TS SDKs suffice.
- Generated surfaces inside artifacts — artifacts stay typed data rendered by the M26 registry.

## Consequences

- Rivet can show rather than describe: "show me 887" renders the real item card and stage list, live.
- The catalog becomes a small, deliberate public surface of the console's components; adding one is a registration
  (rule 4) plus a schema.
- A new dependency family (`@a2ui/agent`, `@a2ui/react`, `@a2ui/web_core`, `@a2ui/markdown-it`) and a generated skill
  that grows Rivet's prompt; the Express format keeps output tokens small.

## Alternatives considered

- **Only Markdown.** Simple, but forces the human to click through to the real view.
- **Hand-built tool UIs per tool (assistant-ui `makeAssistantToolUI`).** Works for a fixed set (ADR-0142's confirm
  cards) but every new view is code; A2UI lets Rivet compose the registered components.
- **Let the model emit HTML/React.** Rejected: executable output, no schema, unsafe.

## Open questions

- Inference format: A2UI Express (fewer tokens) vs direct JSON (simpler to debug) — proposed: Express, with the
  compiler's validation errors surfaced in development.
- Whether §3's "the click is the confirm" holds for DecisionsView/ApprovalSummary or every surface action should open the
  confirm card — proposed: as written (the component already shows the full effect, as the console's own panel does).
