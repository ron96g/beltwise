# ADR-0156: One generic loop — failed checks are retried with feedback

- **Status:** Accepted
- **Date:** 2026-11-30
- **Extends:** ADR-0117 §4 (stage loops), ADR-0114 (Units), ADR-0127 (later runs start from the candidate)

## Context

A failed Unit readiness check left the item `Running` forever ("unit U2 is not ready: readiness check … failed"): the
engine made exactly one attempt per Unit, `loop.when` matched only step outcomes, and the agent never learned what
failed. Loop exhaustion failed the item outright.

## Decision

1. **One loop, signals from a registry** (`internal/loop`, rule 4). `loop.when` is exactly one signal: `outcome: <x>`
   (as before) or `check: failed`; `publish: failed` and `gate: rejected` are seams. `goto` is **optional**: absent
   redoes the block the loop is declared on — the stage, or on a Unit stage **only the failed Unit** (other Units keep
   their progress). The CRD (CEL: exactly one signal) and the compiler validate it.
2. **One attempt counter** (`loopAttempts`): a stage's redos are its visits after the first; a Unit's are its attempt
   runs in the current round after the first. Superseded runs never count, so Restart (M24/M27) resets it. Unit
   attempts have deterministic names (`…-u2-r<round>-a<n>`, the first keeps `…-r<round>`) and an attempt label.
3. **Feedback is an artifact.** Outcome loops deliver what they did (e.g. `code-review-report`). `check: failed`
   records a `check-failures` artifact (control plane, owned by the item, produced-by the failed attempt): per check
   the repository, scope, exit code, extracted failures (an extractor registry, `internal/checkfail`; Go `--- FAIL`,
   `FAIL pkg` and `file:line:` first) and a bounded log tail — taken from the full live log in the transcript store
   (the evidence is clipped to 8 KiB), else the evidence. The re-attempt reads it as an input and starts from the item's
   candidate commit, i.e. the failed attempt's export (ADR-0127).
4. **Exhaustion blocks** (`Blocked`, a human decides) for every loop — replacing "exceeded its loop limit" → Failed —
   with a message naming the block, the signal and the last failure. Restart or Feedback resume it.
5. **Infrastructure failures don't loop.** `CheckRun.status.failureClass` is `check` or `infrastructure`; infrastructure
   is only the clear cases — the command never ran (no sandbox, commit, or check) or a declared tool could not be
   provisioned (ADR-0154). It blocks the item with the reason and consumes no attempt. Anything ambiguous (including a
   timeout) is a normal failure the agent sees.
6. **Visible**: the Unit row's attempt chip (`attempt 2/4 · repo/check failed`; the bound is 1 + maxAttempts), the Now
   strip's attempt, the stage card's `loop used/max`, and Action required for a Blocked item with nothing to answer.

## Consequences

- `factory-plan`'s `implement` declares `loop: { when: { check: failed }, maxAttempts: 3 }`; the developer reads
  `check-failures` first.
- An item no longer hangs on a failed readiness check, and no loop ends an item as Failed.
