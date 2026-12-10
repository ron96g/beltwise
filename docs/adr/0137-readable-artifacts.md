# ADR-0137: Readable artifacts — a renderer registry and a schema-driven fallback

- **Status:** Accepted
- **Date:** 2026-11-30
- **Extends:** ADR-0112/0113 (the phase's main artifact, typed artifacts), ADR-0123 (inline feedback), ADR-0135 (the
  action panel shows what a gate covers)

## Context

Structured artifacts (`pr-review-report`, `implementation-plan`, `units-of-work`, `unit-result`, …) are JSON and the
console showed them as raw JSON code blocks — in the action panel, the phase view, the stage drawer and the run
inspector. A human deciding a gate should read the review, not parse it.

## Decision

1. **A renderer registry in the UI** (`components/artifacts/registry.ts`, rule 4): a dedicated renderer is registered
   per ArtifactType name in one place (`components/artifacts/index.ts`); core code looks it up, never switches on a
   type. `pr-review-report` gets one: the verdict as a coloured badge, summary/rationale as Markdown, accepted and
   required changes as lists, findings grouped by file with severity badges and `line a-b` (+ `(base)` for LEFT), the
   message as Markdown and the suggestion as a code block, general (no-path) findings in their own section.
2. **A schema-driven generic renderer** for every other JSON artifact: a pure view model (`lib/artifact-view.ts`) walks
   the content with the type's JSON Schema — titles (else humanized keys) and descriptions as labels, the schema's
   property order, local `$ref`s, enums as badges, arrays of flat objects as tables, nested ones as cards, strings as
   Markdown, empty values explicit. Raw JSON is never shown by default; a collapsed **Raw JSON** toggle remains for
   debugging. Markdown artifacts render as Markdown; anything unparseable (or YAML) stays a code block.
3. **One choke point.** Every place that shows an artifact goes through `ArtifactBody` → `StructuredArtifact`, which
   reads the item's artifact types from a context the item view provides. The read-only UI API's item detail gains
   `artifactTypes: {name: {format, description, schema}}` for the types it lists (the resolver now keeps the authored
   schema beside the compiled one). Inline feedback keeps working: it anchors on the rendered text.

## Consequences

- A human reads a review, a plan or a Unit result as a document; the raw JSON is one click away.
- A new structured type renders reasonably with no code, and gets a dedicated view by registering one renderer.
