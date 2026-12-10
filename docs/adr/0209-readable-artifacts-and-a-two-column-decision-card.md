# ADR-0209: Readable artifacts and a two-column decision card

- **Status:** Accepted
- **Amended by:** ADR-0210 (Mermaid labels are laid out in their display context)
- **Date:** 2026-12-08
- **Amends:** ADR-0190 (a readable console: the M39 item layout), ADR-0137 (readable artifacts: the M26 renderers)
- **Builds on:** ADR-0130 (neon theme), ADR-0135 (Action required), ADR-0140 (select to give feedback or ask),
  ADR-0109 (browser acceptance tests)

## Context

We measured a real `pr-review` item at 1600px wide. Its **Action required** card stacked the three covered artifacts
(research notes, PR explanation, review report). Each one sat in an inner box with `maxHeight: 480, overflow: auto`
that held 1850–2370px of content. That made nested scroll traps. The criteria checklist and the Approve/Reject buttons
were far below the documents. Prose ran to about 130 characters per line in a fixed 1100px column. Artifact headings
were large and neon-cyan, so they competed with the page title.

## Decision

### 1. No nested scroll areas for artifacts

Wherever an artifact renders (Action required, the Result card, a stage card, the phase view, the stage drawer and the
run inspector), it renders through one `ArtifactPreview` (`ui/src/components/ArtifactPreview.tsx`, used by
`ArtifactBody`, `StageArtifacts` and the phase view):

- A **long** artifact shows a preview of about ten lines (16rem) with a fade-out mask, then a **Read full** button.
  Read full expands the artifact **inline at its natural height**, so the page is the only scroller. The preview clips
  with `overflow: hidden`, never `auto`. **Collapse** brings the toggle back into view, and the toggle keeps focus.
- A **short** artifact (up to about 1.3 times the preview height) renders in full, with no toggle.
- The toggle is a native button with `aria-expanded` and `aria-controls`. Its accessible name starts with its visible
  text ("Read full pr-review-report").
- Keyboard focus or find-in-page that reaches the clipped part expands the artifact, so nothing stays hidden.
- The `SelectionLayer` sits inside the preview, so inline feedback and Ask work on expanded content (ADR-0140).

Where a registered summary exists, Action required shows it above the preview (ADR-0139 §3). The 480px inner scroll
box is removed.

### 2. A two-column decision card

For an open Approval, Action required is a grid in a container-query context (`.sf-decision`):

- **Left column:** the covered artifacts as **tabs** (Mantine `Tabs`, an ARIA tablist with arrow-key navigation), one
  document at a time. There is one tab per artifact type. The gate's final artifact (the decision document) comes
  first, as in the Result card (ADR-0165 §1). A single artifact needs no tab list.
- **Right column:** a **sticky** decision panel (`position: sticky` under the 52px header). It holds the policy note,
  the criteria checklist, the routes, the reason, Approve/Reject and the approver note. It stays in view while the
  human reads. The card does not clip its overflow, which would break sticking.
- When the card is narrower than 1000px (a content column of about 1100px), the panel **stacks** below the tabs.

Clarifications and decision sheets keep their current form.

### 3. Calmer typography inside artifacts

`.sf-markdown` headings use the **text colour** (h1 1.25rem, h2 1.1rem, h3 1rem, `text-wrap: balance`). This amends
ADR-0130 §4: only links carry the neon accent. Paragraphs keep `line-height: 1.6`, gain paragraph spacing and use
`text-wrap: pretty`. Prose blocks (paragraphs, lists, block quotes, headings) are capped at a **75ch measure**. Tables,
code and Mermaid diagrams keep the full width. Both colour schemes use the scheme's text colour.

### 4. Use the width

The main content column grows fluidly up to **1440px** (was 1100px). `WIDE_ROUTES` (the board) still uses the full
width. Prose stays readable because the measure caps it, not the column.

### 5. Fix found during M44: Mermaid labels were clipped

react-markdown wrapped a rendered Mermaid diagram in the fence's `<pre>`. Its monospace font and `white-space: pre`
changed the label text that Mermaid had measured, so labels overflowed their boxes and were clipped (for example,
"gate.check(chan…" on a real discussion). The Markdown `pre` override now unwraps a `mermaid` fence. The diagram
container is `.sf-mermaid`, which resets white-space, line-height, font size and letter-spacing. The `.sf-markdown`
prose rules of §3 (measure, paragraph spacing, heading styles) exclude `.sf-mermaid *`, so a diagram keeps Mermaid's
metrics and the full width.

## Consequences

- An artifact never traps the scroll wheel. The decision is always one glance away while reading.
- A test that clicks content below a preview first presses Read full. In the browser suite, the tests that read
  another covered artifact first select its tab.
- Find-in-page inside a clipped preview expands it (a scroll on the clip box). `hidden="until-found"` cannot clip part
  of one element, so it was not used.
- Proven by AC-M44-1..8 (`ui/test/e2e/m44-readable-artifacts.spec.ts`).
