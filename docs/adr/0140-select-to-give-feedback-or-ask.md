# ADR-0140: Select to give feedback or ask

- **Status:** Accepted — Superseded in part by ADR-0144 (§1 "Ask")
- **Date:** 2026-11-30
- **Extends:** ADR-0123 (inline feedback, the `Feedback` kind), ADR-0107 (asks), ADR-0133/0138 (restart, from a step),
  ADR-0135 (the decide route)
- **Inherited from:** v1 ADR-0071 (inline feedback on artifacts: select → ask or note → submit as one batch), reshaped

## Context

M20 let a human select a passage of the phase's main artifact and submit one note at once. Reviewers work paragraph by
paragraph across several artifacts, want to ask the producing agent about a passage without changing anything, and
want their notes to act as one review: reject the gate they are at, or redo the work.

## Decision

### 1. Select → popover, on every rendered artifact

Every rendered artifact (Markdown and the M26/M28 renderers: plan, decisions, review report, generic) sits in a
**selection layer**: selecting text opens a popover anchored to the selection with two modes.

- **Feedback** creates a **draft** `Feedback` (`spec.submitted: false`): the quote, the comment, the artifact version
  read (`targetRef`), the producing run/agent/stage/step and the author from the principal seam. A note on superseded
  output (a newer version, or a restart) is refused (409). Drafts are highlighted on their passages (the CSS Custom
  Highlight API — the rendered DOM is never mutated) and counted in a sticky **feedback bar**; its drawer edits and
  deletes drafts (`POST /api/v1/feedback/{name}/edit|delete`, drafts only — a submitted note is a record, 409).
- **Ask (read-only)** sends the question with the passage quoted (`> …`) to the producing run's agent as a durable
  ask (the M8 ask, `POST /api/v1/chat/asks` with `run`): the ask is labelled `factory.ai-dlc.io/ask-run` and listed in
  the run inspector's **Ask this agent** thread; the answer appears in the popover. It changes nothing. v2 has no
  conversation kind, so each ask is its own durable run grouped under the run (v1 continued an explain conversation).

### 2. Submit as one batch

`POST /api/v1/workitems/{name}/feedback/submit` (UI listener only) sits behind a narrow `FeedbackSubmitter` port
(`Plan`, `Submit`), implemented by `internal/feedback.Submitter`, which composes the existing `Decider` (M25) and
`Restarter` (M24/M27). It marks every draft submitted with one batch id (`spec.batch`, `spec.submittedBy`), then:

- if the item waits at a human gate whose reject route goes to the **earliest producing stage of the batch or
  earlier**, it **rejects** that gate (reason "Changes requested through N inline feedback note(s)" with the notes);
- otherwise it **restarts** from the earliest producing stage — at the earliest step the notes on it target, when that
  stage has steps (M27).

If the action fails (the gate was decided meanwhile), the batch is unmarked: the notes are drafts again. The item
detail carries `feedbackPlan` — the sentence the bar shows before the click ("Submit will reject gate review-verdict and
send the item back to analyze." / "Submit will restart stage plan at step …"). A `FeedbackSubmitted` event is recorded.

### 3. Delivery once

The next run of the producing stage/step receives every submitted note that no succeeded, non-superseded run has
received yet (a `feedback` input: quote and comment, oldest first — later notes win — and the version the human read).
The run records the names in `status.feedback`; that makes them **addressed**. A failed run, or one a restart
superseded (its output is gone), does not consume them. Each note's state — draft, submitted, addressed — is derived
and shown.

### 4. Scope and authority

All routes are on the UI listener only and write spec only (rule 8, SEC-15/16). The Next proxy's POST allow-list gains
exactly `feedback/{name}/edit|delete`, `workitems/{name}/feedback/submit` and `chat/asks`. A note is data for the
agent; only the reject/restart the batch performs moves the item, through the existing routes' adapters. The M20 route
still creates a submitted note when called without `draft`.

## Consequences

- A review is a set of precise, located notes sent as one decision; a question about a passage is one step.
- A failed or superseded run never swallows a note.

## Alternatives considered

- **Browser-only drafts.** Rejected: lost on reload and invisible to others (v1 rejected it too).
- **A Feedback controller writing status.** Rejected: the receiving run's status already records delivery.
