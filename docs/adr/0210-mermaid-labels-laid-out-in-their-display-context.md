# ADR-0210: Mermaid labels are laid out in their display context

- **Status:** Accepted
- **Date:** 2026-12-09
- **Amends:** ADR-0209 §5 (Mermaid typography), ADR-0112 §4 (Markdown rendering)

## Context

Diagrams in artifacts showed boxes with cut-off labels. Mermaid sizes each box from a label it lays out in a temporary
element; without a container that element sits under `<body>`, while the SVG is shown inside `.sf-markdown`, whose
inherited `overflow-wrap: anywhere` breaks a long token (a path, an identifier) onto extra lines at display time — the
foreignObject, sized for fewer lines, clips them. Reproduced in Chromium (C36 acceptance test, failing before the fix).

## Decision

1. The console renders a diagram with `mermaid.render(id, code, container)`, the container an offscreen
   `.sf-mermaid` inside the diagram's own box, after `document.fonts.ready`, with an explicit `fontFamily`/`fontSize`.
2. `.sf-mermaid` resets every inherited text property that changes layout (`overflow-wrap`, `word-break`, font,
   spacing, `text-wrap`) and neutralises the prose rules for `p`, headings, `code`, `a`, `strong`, `em` inside it; the
   enlarged view carries the same class.
3. Publish-time parsing (`controlplane/mermaid-check`, ADR-0160) is unchanged.

## Consequences

Labels are measured and shown under the same styles; a new prose rule cannot clip a diagram unless it beats the reset.
Plan: correction C36.
