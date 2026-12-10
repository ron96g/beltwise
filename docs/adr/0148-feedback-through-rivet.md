# ADR-0148: Feedback through Rivet

- **Status:** Accepted
- **Date:** 2026-11-30
- **Extends:** ADR-0142 §4 (Rivet's action cards), ADR-0140 (select → feedback; submit as one batch)

## Context

Rivet's `add_feedback`/`submit_feedback` were bare confirm cards: Rivet had to guess an artifact name and an exact quote
(never checked), one confirm per note, and submit showed no preview of what it would do.

## Decision

1. **Anchored notes, validated before the card.** `propose_feedback({item?, notes: [{artifact, quote, comment}]})` is
   a server tool in the chat route: each note must be on a **live** artifact of the item (superseded ones are absent
   from the UI API) and its quote must occur **verbatim** in the content — whitespace-normalised, and for a JSON
   artifact in one of its string values (the text the console renders). Otherwise it returns `{accepted: false,
   problems: [{note, problem, repair}]}` and Rivet re-reads and re-quotes; nothing is shown as approvable. Pure logic in
   `lib/rivet/feedback.ts`.
2. **One proposal card.** The validated result renders as a **FeedbackProposal** (registered tool part): per note the
   artifact type and stage, the quote as a blockquote, an editable comment and a remove; **Add as drafts** (the draft
   route, `via rivet`), **Add and submit** (drafts, then the submit preview, then the final Confirm) and **Cancel**.
   `add_feedback` is removed (no dead code).
3. **Submit with a preview.** `submit_feedback` stays a human action with its own card: it reads the item's
   `feedbackPlan` ("Submit will reject gate … / restart stage …") and the drafts, and only Confirm posts the submit.
4. **Live on the page.** After adding, the page refreshes so the drafts are highlighted and counted in the feedback
   bar; **Show in page** opens the stage and scrolls to the passage (also a WebMCP navigation tool, `show_quote`).
5. Rivet's persona says: propose anchored notes, never claim to edit, group them, offer the previewed submit, ask when
   the target is ambiguous. Ctrl+Enter is each card's primary.

## Consequences

- A note Rivet proposes always lands on a passage the human can see; submit is never blind.
