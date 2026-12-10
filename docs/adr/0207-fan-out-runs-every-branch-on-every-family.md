# ADR-0207: A fan-out runs every branch on every model family

- **Status:** Accepted (implemented with item MM4)
- **Date:** 2026-12-08
- **Amends:** ADR-0181 §4 (fan-out family spread), ADR-0170 §1/§2/§4 (branches, run names, `raisedBy`)
- **Builds on:** ADR-0188 (MM1 spread rules), ADR-0189 (MM2 reachable pool); rules 4, 6, 14, 17

## Context

`spread: families` (ADR-0188) gives each specialist branch **one** family, round-robin. A security finding raised only by
the branch that ran on one family cannot be told apart from a model bias, and a specialty is never seen by the other
family. We want the same specialty run on every family, so the judge sees agreement (or disagreement) across families.

## Decision

### 1. `model.spread: each-family`

A new enum value beside `families` on a `fanOut` step. Every declared branch runs **once per usable family** of the
step's tier: the pool after MM2's reachability filter, the same pool the AgentRun controller selects from. The control
plane (WorkItem controller) expands it; the selection stays pure (`modelselect.EachFamily`, `FirstFit` with a pinned
`Constraint.Family`). Family order is the pool order (deterministic).

- One run per (branch, family), name `<item>-<stage>-<step>-<branch>-<family>-r<round>` (DNS-mapped, bounded as before).
  `spec.fanOut {step, branch, family}` keeps the declared branch; `spec.modelSelection {family, families}` pins the run;
  `status.model` records the chosen model and family as in MM1.
- The step must declare `model.tier` (the pool it expands over): refused by the compiler and a CEL rule. Branch tiers
  and a spread on a plain step are refused as for `families`.

### 2. The family set is resolved once per round

The set is recorded in `WorkItem.status.fanOutFamilies[{stage, step, round, families, diversity, reason}]` (one entry
per stage/step, the newest round) when the round's fan-out starts. A reconcile, a manager restart or a pool change
mid-round never re-expands it; a lost status write is recovered from the round's existing runs
(`spec.modelSelection.families`). A restart or loop is a new round and expands over the pool as it is then.
`maxParallel` and `--max-concurrent-branches` bound the **expanded** runs. The families a `differFrom` avoids are read
when the round starts too: a referenced run that has not yet recorded `status.model.family` avoids nothing, and the set
stays as resolved for the round.

### 3. Fewer than two families

One usable family (or none left after `differFrom` removes the implementer's) runs every branch **once** — no family
suffix, like `families` — with `diversity: unmet` and a `ModelDiversityUnmet` Warning on the item and the runs.
`differFrom` removes the avoided families first; when that empties the set it falls back to the full pool (unmet), as
ADR-0188 §1. No pool: every branch runs once, unpinned.

### 4. Branch ids, best effort and the judge

A run's **branch id** is the declared branch, or `<branch>@<family>` under each-family. Best effort is per id: a failed
run neither retries nor blocks; the `fan-out-summary` names it by id; no successful run → Blocked. The judge receives
every expanded `branch-findings` input (one file per id, its description naming the id to cite) and cites ids in
`raisedBy`/`dropped`; publish validation is keyed by id. The `FamilyStamper` records a cited `<branch>@<family>` as the
declared `branch` plus the observed `family`, so agreement across families reads as one specialty raised by several
families. Artifacts carry the branch label `<branch>.<family>` so families never supersede each other.

### 5. Console

The item detail's branch group lists each declared branch with its runs of the newest round, one per family
(`BranchState.runs[{family, run, phase, findings, message}]`).

## Consequences

- Cost scales with branches × families; workflows raise `maxParallel` accordingly.
- The authored workflows (manifests repository) switch `pr-review` analyze and `factory-plan` code-review fan-outs to
  `spread: each-family` with a higher `maxParallel`; this repository holds only the engine fixture.
