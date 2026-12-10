# ADR-0179: The candidate only moves forward, and a review loop redoes the Units it names

- **Status:** Accepted (design; implemented as item C30)
- **Date:** 2026-12-02
- **Amends:** ADR-0127 §1 (the candidate commit), ADR-0156 (a loop into a Unit stage)
- **Builds on:** ADR-0114 (Units), ADR-0153 (`code-review-report`), ADR-0178 (retry the smallest unit), rules 6, 14, 20

## Context

`harden-controlplane-api-public-file-down-40157` circled `implement → code-review (changes-requested) → implement`
with the same blocking finding every round: *the docs are missing*. U3, the Unit that writes them, had produced them
(commit `49853fb`), yet every later review saw code without them:

```
U3 r25   49853fb  docs(...)              parent 05f0119
U2 r27   f6389ed  fix(...)               parent 05f0119   (49853fb not in its history)
U1 r29   9e7e826  fix(...)               parent f6389ed   (still missing)
```

Two defects in the Unit stage cause it (confirmed by a failing test; the first hypothesis, a stale export from the
previous round resetting the candidate, was wrong — `currentUnitRun` only sees the current round):

1. **A finished Unit's commit was never folded.** A Unit without readiness checks counts as ready the moment its run
   succeeds, and `reconcileUnitStage` checked "every Unit ready" **before** folding that run's export into the
   candidate. The stage advanced with U2's commit as the candidate, so U3's docs commit never reached the review or the
   next round.
2. **A review loop does not redo the Unit it is about.** Readiness CheckRuns were named after the item's *current*
   round, so on every re-entry the Units with checks (U1, U2) found no checks and were redone, while the check-less U3
   stayed ready from its earlier run and never was. The review report does not say which Unit a finding concerns, so
   the engine could not choose.

§1's guard (fold only an export that started from the current candidate) is kept as a defensive invariant: with the
fold now running over every finished attempt of the visit, it is what keeps a stale export from ever moving the
candidate backwards.

The loop is bounded (`maxAttempts: 2`) and ends Blocked, but no number of rounds can succeed.

## Decision

### 1. The candidate only moves forward

A run's export becomes the item's candidate **only if the run started from the current candidate**: the run's recorded
start commit (`status` at run start, ADR-0122 §2) equals `status.candidateCommit` when the export is folded. A stale
export — of a run from an earlier round, or one that started from an older base — is never folded. The candidate is
changed elsewhere only by a restart or re-pin (ADR-0133, ADR-0141), which re-derive it on purpose. A test asserts the
candidate is monotonic within a round: every new candidate descends from the previous one.

### 2. A review names the Units its findings concern

`code-review-report` (next version) gives each finding an optional `units: [<unit id>]`, validated at publish against
the item's `units-of-work` manifest (an unknown id is a repair error). The code reviewer is told the Units and their
files (the manifest is already its input) and attributes each blocking finding.

### 3. A loop into a Unit stage redoes the named Units, from the candidate

When a loop re-enters a Unit stage on a signal other than a Unit's own failed check (for example `outcome:
changes-requested` from `code-review`):

- the Units named by the triggering report's **blocking** findings, and the Units downstream of them (ADR-0178 §2),
  get a new attempt; a blocking finding that names no Unit redoes **every** Unit, in manifest order;
- each attempt starts from the **current candidate** (§1) and receives the triggering report as an input, so it fixes
  the finding on top of all earlier work;
- every other Unit keeps its ready state; a Unit's readiness is judged on its attempt in the current stage visit, so a
  Unit without readiness checks is redone when it is named.

A Unit's own failed readiness check keeps ADR-0156's behaviour (that Unit only, from its failed attempt's commit, which
§1 then folds forward because the attempt starts from the candidate the failed attempt produced).

## Consequences

- No later Unit's work is lost when an earlier Unit is redone; a review loop converges on the finding it raised.
- A review round costs the Units it names, not all of them.
- Cost: a schema bump of `code-review-report`, a publish-time check, and a start-commit comparison in the engine.
- Accepted risk: a reviewer that attributes a finding to the wrong Unit redoes the wrong one; the next review names it
  again, and the loop bound still holds.

## Implementation notes (C30)

- **Confirmed root cause.** The candidate did not move backwards through `recordRunExport` in the reported path —
  `currentUnitRun` is round-filtered. A Unit without readiness checks is ready the instant its attempt succeeds, and
  `reconcileUnitStage` judged the completeness barrier *before* folding that attempt's export, so the last Unit's commit
  (U3's docs, `49853fb`) never became the candidate and the review and the next round started from U2's export. A
  regression test (AC-C30-2) reproduced it. The stage now folds every succeeded attempt of the visit (guarded by §1) before
  the barrier; §1's guard also makes that fold safe and terminating.
- **Readiness checks of a kept Unit** are looked up by the round of the attempt they judged (the check name carries the
  attempt run's round), so a Unit not named by the review keeps its checked readiness across the re-entry; before, a
  Unit with checks was always redone and one without never.
- **The triggering report** is derived, not stored (rule 6): on a re-entry (the stage has live Unit runs of an earlier
  round) the engine reads the newest live artifact with `findings[]` produced by a run of the previous round (the visit
  that sent the item back). No report (e.g. a human reject) redoes every Unit.
- `factory-plan`'s `ai-code-review` step now receives `units-of-work` as an input so the reviewer can attribute findings.

- Known limit: the triggering report is the newest live artifact with `findings[]` from the previous round of any
  non-Unit stage, not tied to the stage whose loop fired. Harmless with one reviewing stage per loop; tie it to the
  loop's source stage when a workflow has two.
