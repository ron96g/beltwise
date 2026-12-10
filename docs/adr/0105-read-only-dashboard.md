# ADR-0105: A read-only dashboard

- **Status:** Accepted (the "never decides" part superseded by ADR-0135)
- **Date:** 2026-11-28
- **Extends:** ADR-0099 (two-plane architecture), ADR-0101 (workflow engine and gates), ADR-0102 (workspace lifecycle), ADR-0103 (check runs and gate evidence), ADR-0104 (outbox and source sync)

## Context

M1–M5 make the factory run end to end, but the only window into an item is `kubectl`. The MVP goal is *demonstrable*:
a person must see an item's stage, its evidence and its transcript. ADR-0099 names a **UI listener** (the decide routes
live there, never on the runtime-facing one), so the control plane already has a place to serve read-only UI data.

## Decision

### 1. A read-only UI API on its own listener

The control plane serves a **read-only** JSON API on a dedicated `--ui-bind-address` listener, separate from the
runtime-facing services listener (ADR-0099, SEC-15/16). It has no write routes and no decide/approve route:

- `GET /api/v1/workitems` — item summaries (`name`, `namespace`, `title`, `phase`, `stage`, `message`, `lastCheck`).
- `GET /api/v1/workitems/{name}` — one item's summary plus its **children** (`AgentRun`s, `CheckRun`s, `Workspace`s,
  `Approval`s, `Clarification`s, `OutboxMessage`s) and the run names to view transcripts for.
- `GET /api/v1/transcripts/{run}` — the run's transcript: the factory's **observed** entries and the runtime's
  **reported** events, kept separate (ADR-0080 §8).

It is backed by the manager's Kubernetes client and the transcript `Recorder` (`Entries`), both already ports.

### 2. A Next.js dashboard

A `ui/` Next.js app (App Router) reads that API and renders: the **items list**, an **item detail** (phase, stage,
evidence/`lastCheck`, children) and a **transcript viewer** (observed and reported visually distinct). It is
read-only — no approve, no answer, no write. Presentational components are pure (props in), so they are testable without
a browser.

### 3. Deferred (seams, not decisions)

Auth and a `Principal` (the API is single-namespace and unauthenticated in the MVP; rule 9 keeps every query scoped and
easy to wrap), streaming/live updates, the approve/answer actions, and the planning/retrospective/knowledge views are
**deferred**. The UI is a window, not a control surface.

## Consequences

- The MVP is demonstrable: open the dashboard, see items move through stages with the evidence and the transcript.
- The UI has **no authority**: it cannot move an item, approve, or answer — that stays in the CRDs and the human gate.
- The UI API is read-only by construction, so it can never become a back door around a gate (rule 8).

## Alternatives considered

- **The UI reads the Kubernetes API directly.** Rejected for the MVP: it spreads cluster credentials to the frontend and
  couples the UI to every CRD; the read API is one seam to wrap with auth later.
- **A write UI now.** Rejected: rule 8 and MVP scope — approvals and answers are durable resources a human edits; the
  actions are a later increment.
- **Persist transcripts as resources.** Rejected: ADR-0099 §2 keeps transcripts in a separate store; the API reads the
  recorder.
