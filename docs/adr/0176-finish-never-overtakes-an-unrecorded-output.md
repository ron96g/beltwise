# ADR-0176: A run never finishes over an unrecorded output, and the tool's answer is recorded

- **Status:** Accepted (design; implemented as item C28); **§1 superseded by ADR-0200** (the in-flight wait was
  removed — it could deadlock on a tool call that never completed, and §2 already guarantees no run finishes over an
  unrecorded output)
- **Date:** 2026-12-02
- **Amends:** ADR-0118 §2 (the `finish` protocol), ADR-0119 (the tool surface records calls; `GET /run/outputs` is a
  plain HTTP route of interface 3 beside the MCP endpoint, because `finish` is not an MCP tool)
- **Builds on:** ADR-0113 §3 (`publish_artifact` is the authority), ADR-0114 (Units), ADR-0156 (one generic loop),
  rules 14, 19, 21

## Context

Live (`harden-controlplane-api-public-file-down-40157`, run `…-implement-u2-r23`): in one model step the agent called
`publish_artifact(source-code)`, `publish_artifact(unit-result)` and `finish` — all three within one second. The
`source-code` artifact was recorded; the `unit-result` was **not**, although its content is valid against the
`unit-result` schema. The data plane reported all three calls `ok` and the run **succeeded**. The engine then waited for
a `unit-result` that would never come: "unit U2 is not ready: no unit-result published", with no retry, because the
attempt had succeeded. The item was stuck until a human restarted it.

Two defects made this possible and one made it undiagnosable:

1. **`finish` can overtake a publish still in flight.** Tool calls of one step run concurrently; `finish` ends the run
   while a `publish_artifact` is pending, so the publish is dropped or refused after the run ended.
2. **A succeeded run with a missing declared output is accepted.** `finish` is documented as "checked before the run
   ends", but the check does not see what the factory actually recorded; the engine then waits for the output instead
   of treating the attempt as incomplete.
3. **The tool's answer is not recorded.** The observed transcript holds the factory tool's *request* only; an
   `accepted: false`, a duplicate or an error is invisible afterwards (rule 14), and the data plane's `ok` means only
   that the transport worked.

## Decision

### 1. `finish` waits for the step's other tool calls

> **Superseded by ADR-0200.** `finish` no longer waits: §2 (below) is the guarantee, and the wait could deadlock on a
> tool call that never completed. Kept for the record.

The data-plane host completes every other tool call of the same step **before** it evaluates `finish`. A `finish` that
arrives while a call is pending is held, not raced.

### 2. `finish` is checked against what the factory recorded

Before the run ends, `finish` asks the factory (the authority, ADR-0113 §3) which of the run's declared outputs are
recorded. A missing declared output is returned to the agent as `finish`'s result ("`unit-result` is declared but not
recorded — publish it, then call finish again"), the same correction path as today's finish problems. The data plane
never decides this itself (rule 19).

### 3. A succeeded run with a missing declared output is an incomplete attempt

As a backstop, when a run ends without a declared output recorded, the control plane does not mark the attempt a
success that leaves the item waiting forever: the run's result names the missing output, and the stage treats it like
a failed attempt — retried through the stage's loop where one exists (ADR-0156; a Unit attempt `-a<n>`), otherwise
`Blocked` with a readable message. Never a silent wait.

**Scope.** The engine waits on a declared output only in a **Unit stage** (the Unit is ready only with its
`unit-result`), so the retry-or-Blocked backstop applies there. In other stages a run without a declared output gets
`OutputsRecorded=False` and the item continues: a later stage that needs the output records it as a missing input
(ADR-0121), so nothing waits silently. Making every declared output mandatory in every stage would be a workflow-level
change (optional outputs) and needs its own decision; C29's stall check (ADR-0178) covers any wait that remains.

### 4. The factory records each tool's answer

The tool surface records the answer of every factory tool call in the **observed** transcript next to its request
(`tool-result:<name>`): `accepted`, `duplicate`, `violations`, `reason` and errors, bounded and redacted. The run
inspector shows it. The data plane's `ok` stays a reported, transport-level event.

## Consequences

- An agent that publishes and finishes in one step can no longer lose an output; if it skips one, it is told before
  the run ends.
- A run that still ends without an output is retried or blocks visibly instead of stalling the item.
- A refused publish is diagnosable after the fact from the observed record.
- Cost: one factory query per `finish`, one more observed entry per tool call.

## Implementation notes (C28)

**Diagnosis.** The control-plane log of the incident was lost, so the exact refusal of the `unit-result` publish is
unknown. The mechanism that let it go unnoticed is reproduced by `dataplane/test/acceptance/c28-finish.test.ts`:

1. OpenCode runs the calls of one model step concurrently. The host evaluated `finish` as soon as it was called, so it
   was accepted while the step's `publish_artifact` calls were still in flight (the stdio MCP shim forwards calls one
   at a time, so the second publish waited behind the first). With the wait disabled the regression test fails: the
   ledger is consulted before `publish:unit-result` is recorded. After an accepted `finish` the runtime removes the
   session, so a publish still pending can be abandoned.
2. The agent could not see the second publish's answer before `finish`, because both calls were in the same step. A
   refusal (`accepted: false`, a validator error, an infrastructure error returned as an MCP `isError` result) is still
   a *completed* tool call for OpenCode, so the data plane reported `ok` for all three calls.
3. `finish` checked only the shape of its payload, not what the factory had recorded, and the AgentRun controller
   marked the run `Succeeded` regardless. The Unit ledger then reported "no unit-result published" and nothing retried
   the attempt.

**What was built.**

- Data plane: an `InFlight` tracker (`dataplane/src/runner/opencode/inflight.ts`). The SDK runtime marks every call
  except `finish` from `execute.before` to `execute.after`. The host's `finish` waits until no call is in flight
  (bounded, 5 minutes by default; when the wait times out, the agent is asked to call `finish` again).
- `finish` asks the factory through a narrow `OutputLedger` port (`outputs.ts`) over the control socket:
  `GET /run/outputs`, authorized by the run-scoped token, answering `{declared, recorded, missing}` for the token's
  run only (`tools.OutputsHandler` + `tools.RecordedOutputs`, uncached reads). A missing output is the correction. A
  draft reported in the payload counts, because the controller records it. An unreachable factory is a correction,
  never an accept.
- Control plane backstop: a finished run gets the condition `OutputsRecorded` (`False`/`MissingOutput` naming the
  missing types), computed with `artifact.Missing`. This is the same definition the ledger route uses. A Unit
  attempt whose condition is `False` is an incomplete attempt. It is retried as `-a<n>` through the stage's loop.
  When no attempt is left, or the stage has no loop, the item becomes `Blocked` with the reason.
- **Scope decision:** a non-Unit stage records the condition but keeps today's behaviour. The engine never waits on a
  non-Unit stage's output, and a later stage that needs the output records it as a missing input (ADR-0121). Blocking
  every stage on every declared output would also make each declared output mandatory for every outcome. That is a
  workflow-level change and needs its own decision.
- The tool surface records `tool-result:<name>` after each call (`tools.Answer`: JSON, or `{"error"}` for an error,
  redacted, at most 8 KiB). The console's transcript adds an accepted/refused/duplicate/error badge to these entries.
