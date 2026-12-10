# ADR-0123: Inline feedback on an artifact reaches the next run

- **Status:** Accepted
- **Date:** 2026-11-29
- **Extends:** ADR-0113 (artifacts), ADR-0121 (the intent artifact / artifact-mediated stages), ADR-0101 (gates)
- **Inherited from:** the v1 reference implementation (ADR-0071)

## Context

The factory's console must let a human **tell an agent what to change** — not only approve or reject at a gate. v1's
mechanism (ADR-0071) was **inline feedback**: the human selects a passage in an artifact, leaves a note, and the
**next run of the stage/step that produced that artifact** receives the notes and revises its output. v2's console is
read-only, so this capability is missing.

## Decision

### 1. A `Feedback` resource annotates an artifact version

A **`Feedback`** CR records one inline note: `workItemRef`, `targetRef` (the exact `Artifact` the human read),
`producedBy` (the `AgentRun`/agent/stage/step that produced it — so the note reaches the right next run), `quote` (the
selected passage), `comment`, `author`, and `submitted` (set when the human submits the batch; absent for a draft). It
is owned by the item.

### 2. The next run of the producing stage/step receives it

When the item's next run of that stage/step starts, the engine delivers the item's **submitted** feedback for it as an
**input** — a file the agent reads (like every other input, ADR-0121), never a shared prompt. The agent is told the
passage it is being asked to revise and the comment, and its new output supersedes the old artifact (ADR-0113 §1).

### 3. The console can write it

The UI API exposes a **write** route for feedback on the UI listener only (never the runtime-facing one — SEC-15/16),
behind the read-only console's existing seam. The console renders an artifact and lets the human select a passage and
submit a note (or a batch); a submitted note is visible on the artifact until the next run consumes it.

## Consequences

- A human steers an agent's output **without** editing artifacts or writing a new item: select, comment, submit.
- Feedback is a **resource** (auditable, owner-referenced), and it is delivered as **data** (an input), consistent with
  ADR-0121.
- The console gains its first write path; it stays on the UI listener and never becomes a decide route for the runtime.

## Alternatives considered

- **Edit the artifact directly.** Rejected: artifacts are immutable (ADR-0113 §1); feedback is a note *about* a version.
- **Carry the feedback in the run's prompt.** Rejected: ADR-0121 — context travels as artifacts/inputs, not a prompt.
