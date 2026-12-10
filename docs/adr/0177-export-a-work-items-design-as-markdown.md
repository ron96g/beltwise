# ADR-0177: Export a work item's design as one Markdown document

- **Status:** Accepted (design; implemented as item M38)
- **Date:** 2026-12-02
- **Builds on:** ADR-0113 (artifacts and their types), ADR-0137 (readable artifacts: a renderer registry and a
  schema-driven fallback), ADR-0149 (the decision ledger), ADR-0123/0140 (feedback), ADR-0112 §3 (the read-only UI
  API), ADR-0169 (the factory as an MCP server, X1), rules 4, 8, 9, 16, 22

## Context

The factory runs locally for now, so colleagues cannot open the console. A work item's design — its intent, the spec,
the plan and its decisions, the domain model, the validation plan, the verification result, the pull request
description — lives as artifacts that only the console renders. To share a design, a human copies pieces by hand, and
JSON artifacts (most of the plan) have no shareable form at all.

## Decision

### 1. One Markdown document per item

The factory exports a work item's **design** as **one Markdown file**, readable as is on GitHub, GitLab and Confluence:

1. a title and **item metadata** (source and its link, repositories, pinned commit, pull request link, workflow, phase
   and stage, export time);
2. a **table of contents**;
3. the item's **intent** (the live `signal`, ADR-0175);
4. one section per **design artifact**, in workflow order (phase → stage → step), each headed by its type and the stage
   that produced it;
5. the **answered decisions** (the decision ledger: question, choice, note, when answered);
6. the **feedback notes** (submitted feedback: the quoted passage, the note, its state).

Only **live** artifacts are exported — superseded and restart-superseded ones never. Mermaid diagrams stay ```` ```mermaid
```` blocks, so the forges render them. Nothing secret is included (rule 16): the export reads only what the read-only
UI API already serves.

### 2. Which artifacts are "design" is declared on the type

A typed, optional field on the `ArtifactType` definition CRD, `spec.export.design: true`, marks a type as part of the
design export (rule 4 — no list of type names in code). Initially: `signal`, `spec`, `implementation-plan`,
`domain-model`, `units-of-work`, `validation-plan`, `verification-report`, `pr-description`. Other
types (research notes, unit results, check evidence, review reports) are not exported. An unmarked type is never
exported; an operator changes the set by editing the definition.

### 3. JSON artifacts are rendered as Markdown on the server

A JSON artifact is rendered to Markdown (headings, lists, tables) — never as raw JSON — by a **Markdown renderer
registry** in the control plane keyed by ArtifactType name (rule 4), with a **schema-driven generic renderer** as the
fallback (labels, order and enums from the type's JSON Schema; arrays of objects as tables or sections; Markdown
string fields inlined). Dedicated renderers are added only where the generic one reads badly (initially the
implementation plan's decisions and the PR description's What/Why/How/Tests/Risk). The console's React renderers are
not reused: the export must be produced without a browser so that the MCP server (X1) can serve it too.

### 4. One read-only route, two triggers

- `GET /api/v1/workitems/{name}/export.md` on the read-only UI API returns `text/markdown` with a
  `Content-Disposition` filename (`<item>-design.md`). It is a **read**: it changes nothing, so it belongs on both the
  read seam and, later, the MCP server (it is not a write route; rule 8 is untouched). It is namespaced and goes through
  the same `Principal` seam (rule 9).
- The console's item header gets an **Export** button that downloads it through the same-origin read seam.
- X1's `download_artifact`/export tool calls the same function when X1 is built (a seam now, not built here).

### 5. Deterministic and bounded

The same item state exports the same bytes apart from the export timestamp (stable order, stable rendering). The
document is bounded (a per-artifact and a total size cap); a cut is stated in the document, never silent.

## Consequences

- A design can be shared as one file that renders on any forge, without access to the factory.
- The design set is a definition change, not a code change.
- Cost: a Go Markdown renderer registry beside the console's React one — two renderings of the same types, kept close
  by tests on shared fixtures.
- Not covered: exporting a whole item or a hand-picked set, a zip, PDF or Confluence publishing; added later if needed.
