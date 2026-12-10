# ADR-0150: The validation plan has a schema

- **Status:** Accepted
- **Date:** 2026-11-30
- **Amends:** ADR-0147 §3 (the `{id, manual: true}` check entry is no longer accepted)

## Context

`validation-plan` was `format: json` with no JSON Schema, so planners drifted from the skill's shape: live on
`spectre-…-moiqe` it held `criteria[{criterion, checks, manual: "<text>"}]`, `prerequisites` and
`manualReview[{reviewFocus, review}]`, and C11's validator tolerated a `{id, manual: true}` check variant.

## Decision

1. **One canonical shape**, the validation-planning skill's, as a draft-2020-12 JSON Schema on the `validation-plan`
   ArtifactType (version 1, `additionalProperties: false`, descriptions that guide the planner, Go+Python-compatible
   patterns): `criteria[{id, description, checks, manualReviews?}]` (at least one check, or `checks: []` with a manual
   review), `checks` and `preflight` as `repository/check` strings, optional `units` (the units-of-work shape),
   `manualReview[{id, focus, criteria}]`. A manual obligation is `manual: {reviewFocus, review}` with `review`
   required (also in the `units-of-work` schema).
2. **Publish validates only the canonical shape.** The schema refuses a drift with structured violations naming the
   fields; beyond it, `planvalidate` checks the references: a criterion's `manualReviews` and a manual obligation's
   `review` name a `manualReview` id, and a manual review covers listed criteria; declared checks as in ADR-0147. The
   drift tolerance is removed from the validator — publish is where the planner repairs.
3. The skill shows the shape exactly (with a human-verified criterion); the planner prompt points to it.
4. The console's Validation plan tab stays tolerant of already-recorded drift artifacts.

## Consequences

- A validation plan is machine-readable in one shape; a drift is repaired before any review.
