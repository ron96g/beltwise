# ADR-0190: A readable item detail

- **Status:** Accepted (implemented as item M39, a first pass)
- **Date:** 2026-12-04
- **Builds on:** ADR-0112 (phase-centric item view), ADR-0133 (usable console), ADR-0135 (Action required),
  ADR-0137 (renderer registry), ADR-0156 (attempts), ADR-0165 (the Result card), ADR-0177 (`export.design`), rule 4

## Context

On the live factory an item page is 9,000–18,000 px tall. The same artifact renders in full up to three times (Action
required, Result, the stage card); every CheckRun attempt and every unit-result/verification-report of every attempt
is listed, each check row repeating the sandbox evidence header; the panels (Units, Verification, Checks, Metrics)
render below the stage cards whatever phase is selected; a failure is said four or five times. Once an item is in
implementation, what was planned and designed is hard to find again.

## Decision

1. **Tabs.** Below a compact header and one status line (the Now strip, the failure banner), the item detail has four
   tabs (Mantine `Tabs`), the selection kept in the URL (`?tab=overview|plan|implementation|activity`; unknown →
   overview) so it survives a reload and is linkable; Rivet's navigator gains `selectTab`.
   - **Overview** — Action required, Result, handed-over threads, the phase row and the selected phase's stage cards.
   - **Plan & Design** — the approved plan and design, whatever stage the item is in (§2).
   - **Implementation & checks** — Units of work, Verification and Check evidence, newest attempt only (§3).
   - **Activity** — runs, checks, transcript, Metrics, description and context.
2. **What Plan & Design shows (generic, no workflow names).** The newest live artifact of each type that
   - is flagged `ArtifactType.spec.export.design` (exposed read-only as `artifactTypes[t].exportDesign`), and
   - was produced by a workflow stage **before the first stage that produced code** (the first stage with a CheckRun
     or a Unit-carrying run; with neither, every stage), and
   - is **approved**: a live Approval of its **covering gate**, created after the artifact, was approved. The
     covering gate is the producing stage's own gate; for a stage without one, the first later gate that reviews the
     type, else the next later gate.
     *Amended 2026-12-04:* the first version accepted any approved gate at or after the stage, which showed a plan
     whose own gate was still open or rejected once a later gate was approved.
   This keeps the intent (`signal`, not a workflow stage), the verification report and the PR description out without
   naming them. Only the latest approved version is shown (no version switcher yet). An unflagged type (or a control
   plane that does not expose the flag yet) is never shown — a fallback to "every type" was tried and buried a
   `pr-review` item's tab under every branch's findings. Artifacts render through the M26 registry, selectable for feedback (ADR-0140).
3. **Newest attempt only.** Checks and the Verification panel's attempt-bearing artifacts are grouped by the
   attempt-free base of their name (`…-r<round>[-a<attempt>]`, the same rule as `loop.NewestAttempts`; an artifact by
   its producing run's name); only the newest of each group is shown, with an "N earlier attempts" toggle. A check row
   drops the `=== sandbox: …` header lines (kept in the log drawer) and its result chip is never truncated.
4. **Each artifact once.** An artifact the Action required panel shows in full is, in Result, a one-line reference;
   a stage card's details skip it with a pointer to Action required.
5. **Each failure once.** One banner carries the item's message; the header does not repeat it; failed children fold
   under it ("N related failures"); the "Now in" card is omitted when the item failed or is blocked.

## Consequences

- The page shows one tab's content; the planned work stays one click away.
- `ArtifactTypeSummary` gains an optional `exportDesign`; nothing else in the UI API changes.
- Deferred: the items list, the generic JSON renderers, a version switcher for Plan & Design, and the inception
  phase's main artifact (it still picks the newest artifact of the phase; Plan & Design now gives the plan a home).

## Amendment (M41): a readable items list

The items list gets the same treatment. One long message (a mirror error with paths and run names) made a row ~250 px
tall, phase badges were clipped to one letter, and evidence, stage and workflow wrapped. Every row now reads on one line
(the title on at most two):

- **Message**: one line with an ellipsis; a long message shows its first clause (before the first `": "`) — a cheap,
  generic shortening; the full text is in a multiline tooltip and the `title` attribute; Failed/Blocked in red.
- **Phase**: the badge is never clipped; "needs you" is a compact icon badge (`aria-label="Action required"`).
- **Evidence**: a coloured chip (`name: result`, or "No check yet") with the full evidence on hover.
- **Stage / Workflow**: small monospace, `nowrap`. **Title**: clamped to two lines, the full title on hover.

Presentation only: no API change, the search, Live, Sync, New item and the stable order are unchanged.
