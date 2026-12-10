# ADR-0159: The verification report has a schema and reads as a document

- **Status:** Accepted
- **Date:** 2026-12-01
- **Amends:** ADR-0157 (the verifier's output shape), ADR-0137 §1 (one more dedicated renderer)

## Context

`verification-report` was `format: yaml` with no schema. The verifier published free-form YAML (`commit`,
`repository`, `outcome`, `evidence_status`, `criteria[{id, status, evidence}]`, `gaps`) with statuses it invented
(`satisfied-by-inspection`, `unverified-execution`, `manual-review-pending`). Nothing refused a drift, the release
manager and the human at the release gate read a different vocabulary each run, and the console's renderer registry
only renders JSON, so the report showed as a raw text block.

## Decision

1. **A versioned draft-2020-12 JSON Schema** on the `verification-report` ArtifactType, `format: json`
   (version 1, `additionalProperties: false` everywhere, bounded lengths and counts), like ADR-0150's validation plan:
   `commit` (a hex sha), `repositories[]` (names), `outcome`, `evidenceSummary` (text), `criteria[{id, description?,
   status, evidence, checks?, manualReviews?}]` (at least one), `gaps[]` (strings).
2. **`outcome` is `pass | partial | fail`** — the verification skill's existing verdict vocabulary (its definitions
   stay: `pass` every criterion has a passing check, `partial` nothing failed but some criteria are not proven by a
   check, `fail` a check failed or a criterion is violated). Keeping it avoids a second vocabulary for the same verdict
   at the release gate; the per-criterion statuses carry the finer detail.
3. **A criterion's `status` is exactly one of six**: `verified` (a check in the evidence passed), `failed`,
   `satisfied-by-inspection`, `awaiting-evidence` (the check is missing or pending), `manual-review-pending`,
   `not-covered`. `publish_artifact` refuses any other value with its structured repair error naming the field.
4. **Cross-checking criterion ids** against the item's `validation-plan` is a **seam**, not done: the report traces
   acceptance criteria *and* automated obligations, so a strict id match would refuse legitimate obligation rows; it
   can be added later as a per-type publish validator (the C11/C13 hook) once the obligation ids are part of the trace.
   The same hook is the seam for two **outcome consistency** rules JSON Schema cannot express: the report's `outcome`
   agrees with the verify run's outcome, and `pass` has no `failed` criterion. Until then the **run's outcome is
   authoritative** — it drives the `verified-checks` gate; the report's `outcome` is presentation for the human.
5. **A dedicated console renderer** registered for `verification-report` (ADR-0137 §1): a header with the outcome
   badge and the commit, the evidence summary, a criteria table with a colour-coded status badge per row and the
   evidence as Markdown (so `repo:path:line` references read as code), the gaps as a warning alert; the Raw JSON toggle
   and inline feedback are the shared `StructuredArtifact`'s. A **stage-card summary** (`"2/6 verified · 3 awaiting
   evidence · 1 manual"`) is registered in the summary registry.
6. **Old YAML reports keep rendering as before.** The renderer is chosen only for a JSON artifact; a stored
   `format: yaml` artifact still renders as a code block, and the summary falls back to the generic one for a value
   that is not the v1 shape. Nothing is migrated.
7. The verifier agent and the `verification` skill state the shape and the statuses with an example (the example is
   validated against the schema by the acceptance test, so they cannot drift).

```mermaid
flowchart LR
  V[verifier run] -->|publish_artifact| P{JSON Schema v1}
  P -->|violation| R[repair error naming the field] --> V
  P -->|valid| A[Artifact verification-report]
  A --> UI{console}
  UI -->|format json| D[VerificationReport view + stage summary]
  UI -->|legacy format yaml| Y[raw code block]
```

## Consequences

- A drifting verifier repairs at publish; the release gate reads one vocabulary.
- The report reads as a document in the console, in both colour schemes.
- Reports produced before this change stay readable as raw YAML.
