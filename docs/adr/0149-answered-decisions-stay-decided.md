# ADR-0149: Answered decisions stay decided

- **Status:** Accepted
- **Date:** 2026-11-30
- **Supersedes in part:** ADR-0139 §1 (an answer is carried only when the decision's question/options are unchanged)

## Context

On `spectre-…-moiqe` the human answered D1–D3, then D4 ("other" + a note). The regenerated plan kept D1–D4 as open
decisions (flipped to optional, the answers paraphrased into `rationale`, "other" added as an option) and added D5.
ADR-0139 carried an answer only when the decision's question and options were unchanged, so the next sheet re-asked
D1–D5. An answered decision must be decided: never asked again, and shown with the human's choice.

## Decision

1. **The decision ledger** (`internal/decisions`): derived from the item's live, answered decision Clarifications —
   `id → {question, choice, note, by, at, clarification}`, newest answer per id wins. One derivation serves the engine,
   publish and the UI API (`ItemDetail.decisionLedger`, read-only).
2. **Plan shape** (implementation-plan schema v2): `resolved: [{id, question, choice, note?, appliedIn}]` holds the
   decided decisions verbatim from the ledger and where the plan applies them; `decisions` holds only open ones. A
   planning run of a stage with answered decisions receives the ledger as a `decision-ledger` input (replacing
   `plan-decisions`). The decision-sheet skill and the planner say so; "other" is recorded as a resolution, never added
   as an option (c0c6ab5's rule stays).
3. **Publish validation** (the C11 validator registry): a `decisions[]` entry whose id is decided → "D4 is already
   decided (other: …); move it to `resolved`"; a `resolved` entry must be a ledger entry with the same choice and note
   (no invented or paraphrased resolution); a decided decision missing from `resolved` is refused.
4. **Engine:** matching is by **id** — the decisions Clarification asks only decisions without a ledger entry; a
   re-worded decision with a decided id is a planner error caught at publish, never a re-ask. Answering re-runs the
   stage as before.
5. **Recovery (generic):** an open sheet that still asks decided decisions accepts answers to the open ones only —
   decided ones are recorded `(decided earlier) …` — and a sheet whose required decisions are all decided re-runs the
   stage without a human. So the live `…-r31` (D1–D5) needs only D5.
6. **Console:** DecisionsView shows a **Decided** section (question, the choice or the "other" note, who/when, where
   applied) above the **Open** decisions; decided ones are never answerable; the progress line counts both.

## Consequences

- A human answers each decision once. A plan that forgets a decision or re-opens it is repaired before any human sees it.
