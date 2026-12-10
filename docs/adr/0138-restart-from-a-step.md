# ADR-0138: Restart from a step

- **Status:** Accepted
- **Date:** 2026-11-30
- **Amends:** ADR-0133 §1/§2 (restart re-enters a whole stage)

## Context

A multi-step stage (e.g. `pr-review`'s `analyze`: research-change → explain-change → review-change) is expensive to
redo from its first step when only a later step went wrong.

## Decision

1. `WorkItem.spec.restart` gains `step` (requires `stage`, a CRD CEL rule). The route `POST /api/v1/workitems/{name}/
   restart` takes `{stage?, step?}` and answers 400 for a step without a stage or a step the stage does not declare (an
   agent stage's only step is its own name), validated against the compiled workflow.
2. The engine re-enters the stage with a fresh round (so run names never collide) and records `status.startStep`. The
   stage's **earlier steps keep their latest live runs and artifacts** and are not re-run — the step-stage loop reuses
   a kept step's succeeded run instead of creating one. The chosen and later steps of the stage (runs and the artifacts
   they produced), every later stage, and the stage's checks and open approvals/clarifications are superseded exactly as
   in ADR-0133 (history kept; in-flight superseded runs cancelled). The re-run step reads the kept artifacts as inputs.
3. The first step, or a stage with at most one step, is a plain stage restart; an unknown step is a `RestartIgnored`
   Warning event, handled, no change. Every other stage entry clears `startStep`; while it is set, only the current
   round counts as a visit of that stage for the loop bound (the kept runs belong to the restarted visit).
4. The console's Restart dialog gets a step selector (default "from the first step"), and each step row of the stage
   cards and the run inspector offers **Restart from here** behind a confirm.

## Consequences

- A late step is redone without paying for the earlier ones; history stays visible and is never read as current.
