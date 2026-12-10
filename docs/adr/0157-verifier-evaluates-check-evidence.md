# ADR-0157: The verifier evaluates delivered check evidence

- **Status:** Accepted
- **Date:** 2026-11-30
- **Extends:** ADR-0121 (stages communicate through artifacts), ADR-0155 (scope), ADR-0156 (attempts, `checkfail`)

## Context

factory-plan's `verify` step finished `partial` live: "required check evidence was absent and local make test failed
offline". The verifier's text was v1's ("evaluate 'Current verification evidence' … otherwise run the tests
yourself"), but v2 never delivered check evidence, and the agent sandbox has no network by design.

## Decision

1. **A `check-evidence` artifact** (ArtifactType with a JSON Schema): the candidate commit and, per check, repository,
   check, scope, result, exit code, producing stage and CheckRun, extracted failures (the C18 `checkfail` registry)
   and a bounded log tail (a passed check keeps 1 KiB). It is built (pure, `internal/evidence`) from the item's
   **finished, live, newest-attempt** CheckRuns of `status.candidateCommit`; the newest-attempt rule is one shared
   function (`loop.NewestAttempts`, moved from the UI, rule 20).
2. **A produced input.** A step declares `inputs: [check-evidence]`; when its run resolves inputs, a registry of
   control-plane input producers (rule 4) records the artifact on demand, owned by the item, once per round
   (`<item>-check-evidence-r<round>`). With no evidence for the candidate nothing is recorded and the input is
   reported missing (the existing `Inputs` condition) — never fabricated, and an older round's artifact is never
   delivered in its place.
3. **factory-plan `verify`** declares it. The verifier and the `verification` skill evaluate it against the spec and
   validation plan, never run builds or tests (the `shell` tool is removed; read/grep/glob only), name what no evidence
   covers, and leave manual obligations to code review and the PR (ADR-0153).

## Seam

The verified-checks gate's own CheckRun still runs **after** the agent; running it before the verify step (so its
result is in the evidence) is a later change.
