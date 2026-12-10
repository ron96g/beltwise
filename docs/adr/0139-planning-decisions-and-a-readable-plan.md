# ADR-0139: Planning decisions and a readable plan

- **Status:** Accepted — Superseded in part by ADR-0149 (§1 answer matching)
- **Date:** 2026-11-30
- **Extends:** ADR-0114 (Units), ADR-0135 (the human acts in the console), ADR-0137 (readable artifacts)
- **Inherited from:** v1 ADR-0045/0046 (the decision sheet; answering never approves the plan)

## Context

`factory-plan`'s `plan` stage produces an `implementation-plan` with a decision sheet (`decisions[] {id, question,
options, recommendation, rationale, required}`), but nothing asked a human to decide: the plan went straight to its
review gate. Separately, a live `units-of-work` (U3 and U4 both delivering AC7, both with an `O1`) was refused because
obligation ids were unique across the manifest. And the Inception phase was a wall of artifacts.

## Decision

### 1. Plan decisions are answered through a Clarification

- When a stage's steps succeed and its newest live output carries a decision sheet (a top-level `decisions[]` — no type
  switch), and a **required** decision is unresolved, the engine creates one `Clarification` per stage visit
  (`<item>-<stage>-decisions-r<round>`, owned by the item, annotated `factory.ai-dlc.io/decision-artifact` — an annotation, since an artifact name can exceed a label value's 63 bytes) carrying the
  decisions structurally (`spec.decisions`, typed; `spec.questions` holds the texts) and blocks the item before the
  stage's gate (durable, rule 6).
- The M25 route `POST /api/v1/clarifications/{name}/answers` accepts `{answers: [{decisionId, choice?, note?}]}` behind a
  narrow `DecisionAnswerer` port: a known decision, answered once, a choice among its options or `other` with a note,
  every required decision answered (else 400; 409 when answered or superseded). It writes `spec.decisionAnswers` and
  fills `spec.answers` (an unanswered optional decision takes its recommendation), recording the console principal.
- Once answered, the engine **re-runs the stage once** (a fresh round); the runs of that stage receive the answers as a
  `plan-decisions` input. **Answering never approves the plan**: the regenerated plan goes to the gate as before.
- An answer is **preserved** for a regenerated sheet when the decision's id, question and options are unchanged, so the
  same decisions are not asked again; a changed decision is asked again. A superseded (restarted) clarification is
  history and is not counted.
- The console's **DecisionSheet** (in the Action required panel and the plan's Decisions tab) shows each decision as a
  card — question, rationale (Markdown), options as buttons with **Recommended** marked (pre-selected only for an
  optional decision), **Other** with a text field, an optional note, a required marker and validation — and submits
  once, after a confirm. Previously given answers are shown read-only.

### 2. A criterion may be delivered by several Units

Obligation ids are unique **within their Unit**; criterion coverage is the union of the Units' criteria. The readiness
ledger and the readiness checks were already keyed per Unit, so an obligation is identified by (unit, obligation). The
`validation-planning` skill says so.

### 3. Readable long phases

Each stage card shows a one-glance **summary** of its main artifact even when folded — a per-type summary registered in
the M26 registry (`classification` badges, `triage-decision` outcome + reason, `research-notes` first paragraph +
counts, `implementation-plan` decisions open/answered + units + criteria, `units-of-work` counts), else a generic one
(a title/first text field, or Markdown's first paragraph). The full artifacts sit behind **Show details** (fold state
persisted). A stage whose outputs include a registered stage view renders it there: the plan gets the tabs **Decisions
| Spec | Units | Validation plan** (Units as a table of dependencies, criteria and obligations; validation checks as a
table).

### 4. One readable place per thing (follow-up)

- **Everything below the stage cards folds** (per item and card, persisted): the phase's main artifact shows a summary
  line and is folded when the phase already shows its stage cards (they carry the same artifact); Metrics is folded with
  a one-line summary.
- **The plan has one home: the plan stage card.** There is no Planning panel. The plan (Decisions | Spec | Units |
  Validation plan) lives only in the plan stage card's tabs. Open decisions (an open decisions Clarification) are
  answered in **Action required** at the top; the plan stage card then opens on its Decisions tab with the same
  DecisionsView read-only and an **Answer in Action required ↑** link.
- **The DecisionsView** is the decision sheet's one visual language, registered as the `implementation-plan` renderer
  (the plan's summary, its decisions, its risks as a list, the rest via the schema-driven renderer): a progress header
  ("2 of 4 decided · 2 required open") and per decision a compact card — id badge, the question, Required/Optional and
  answered/open badges, the options as radio rows with **Recommended** marked and the chosen answer highlighted with
  who/when, the rationale behind **Why**. In Action required the same cards are interactive (radio rows, Other + text
  field, note) under one **Submit answers & update plan**.
- **A plan from before decision Clarifications** (required decisions open, no decisions Clarification, the item at or
  past the plan stage, or Failed) shows **Restart from plan to answer these decisions** in the plan stage card's Decisions tab, with a restart of the plan stage
  (the existing restart route); no Clarification is created after the fact.

## Consequences

- A plan's open choices are decided by a human before review, and the plan is regenerated with them.
- A criterion may legitimately span Units without the manifest being refused.
- A long Inception reads as a few lines; details are one click away.
