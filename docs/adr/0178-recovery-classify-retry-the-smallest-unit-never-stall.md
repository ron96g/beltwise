# ADR-0178: Recovery — classify why work stopped, retry the smallest unit, never stall

- **Status:** Accepted (design; implemented as item C29, with the implementation exceptions below)
- **Date:** 2026-12-02
- **Builds on:** ADR-0156 (one generic loop: attempts, `failureClass`, Blocked), ADR-0114 (Units), ADR-0133/0138
  (restart from a stage or a step), ADR-0176 (a missing output is an incomplete attempt), ADR-0174 (one data root),
  ADR-0152 (activity and staleness), rules 6, 8, 14, 20

## Context

One item (`harden-controlplane-api-public-file-down-40157`) stopped three times in one day, each time for a different
reason, and each time the only way forward was a human **restart of the whole stage**:

1. its Workspace pointed into a deleted directory (the factory had run from a scratch checkout);
2. a `unit-result` was lost because `finish` overtook the publish (ADR-0176); the item **waited forever**;
3. U3 called `finish` 37 times and every call was ignored, until the step budget failed the run and the **item failed** —
   the data plane was running half-edited code from the working tree another agent was changing.

The implement stage had U1 and U2 ready; restarting it redid both to retry U3. For a plan of *n* Units, a failure in the
last one costs *n* Unit runs. Only one kind of failure retries on its own today (a failed readiness check, ADR-0156);
a failed run fails the item, and a lost output stalls it.

## Decision

### 1. Every stop has a class, and the class decides the response

When a run or check ends without the result the stage needs, the engine classifies it:

| Class | Examples | Response |
|---|---|---|
| `infrastructure` | data-plane crash or timeout, provider 5xx, a lost publish, a missing workspace, a refused tool call that is the factory's fault | retry the **same attempt**, bounded (`maxInfraRetries`, default 2), without using the agent's attempts |
| `agent` | the step budget is reached, no `finish`, a declared output missing (ADR-0176), an output refused at publish until the end | a **new attempt** of that Unit or step, bounded by the stage's attempts, with an `attempt-failure` input (what happened, the last summary, the step count) |
| `work` | a check fails, a review rejects | the existing loops (ADR-0156, review loops) — unchanged |
| `human` | attempts or retries used up, an unclear requirement | **Blocked** with the class, the reason and the action that resumes it — never `Failed`, never a silent wait |

`CheckRun.status.failureClass` (ADR-0156) gains its sibling `AgentRun.status.failureClass`; the run's result keeps the
reason. `Failed` stays for an item a human closes as failed.

### 2. Retry the smallest unit

A retry re-runs only what the failure invalidates:

- **a Unit:** a new attempt of U<sub>k</sub> from the commit its last attempt started from. Units that U<sub>k</sub>
  does not reach in the dependency graph keep their ready state; only Units **downstream** of U<sub>k</sub> are redone,
  because their base changes. A failure in the last Unit costs one Unit.
- **a step:** the failed step only; earlier steps keep their artifacts (as ADR-0138).

The same granularity is a **human action**: **Retry** on a Unit row and on a failed step (a narrow write route on the UI
listener, like Restart; spec-only `WorkItem.spec.retry {id, unit | step}`, handled once per id).

### 3. Never stall

An item is **stalled** when it is not terminal, not Blocked, not waiting at an open Approval, Clarification or watch
gate, and nothing of its current round is pending (no running or queued run or check, no undelivered outbox message).
The engine checks this every reconcile; a stalled item is classified as in §1 (a missing output → `agent`, a missing
child → `infrastructure`) and handled — it never waits for something nothing will produce. A stall is recorded as a
Warning event and shown on the Now strip.

### 4. A budget for the whole item

Per-attempt bounds do not stop an item that fails in many places. The item has a **recovery budget** (automatic retries
plus agent attempts across all stages, default 10, per Workflow overridable); when it is used, the item is Blocked for a
human with the history of what was retried and why.

### 5. The factory never runs code that is being edited

A run's data-plane code is fixed when the factory starts (the data plane's entrypoint is resolved from a **pinned copy**
of the build, not from a working tree that changes under it). A local `make run` copies the data plane into the data
root (ADR-0174) at startup; a cluster uses the image. Changing the data plane needs a factory restart, as changing the
control plane already does.

## Consequences

- A failure costs the smallest retry that can fix it; a human only acts when the factory cannot.
- No item waits forever; every stop has a class and a reason in the console.
- Cost: one more status field, a stall check per reconcile, a retry route and a pinned data-plane copy.
- Accepted risk: an `infrastructure` misclassification retries an agent's mistake once or twice more; the budget bounds it.

## Implementation exceptions (C29)

Two stops ADR-0156 already governs keep their existing, proven behaviour rather than the §1 same-attempt retry; they are
explicit exceptions, not omissions:

- **An infrastructure `CheckRun`** (a check that never ran properly: the sandbox, commit or a declared tool) keeps
  ADR-0156 §5: the item is `Blocked` at once with the reason and **no attempt is consumed and no CheckRun is retried**
  (AC-C18-5, AC-C29-13). Same-attempt infrastructure retry applies to `AgentRun` stops (a local runner interrupted, a bad
  result, a missing workspace during a run, a provider failure), where retrying can succeed.
- **A `Workspace` preparation failure** (a bad ref, a clone error, an unresolvable profile) is a definition or
  configuration error and still ends the item `Failed` with the message (AC-M24-12, AC-C29-13). §1's "missing workspace"
  is a run whose workspace disappeared while it ran — an `AgentRun` infrastructure stop, retried then blocked.

Implementation notes (C29):

- **Crash exits are infrastructure.** The data plane's provider failures and the real `runner.ts` crash exits (no agent
  delivered, a thrown `runner.run`, a thrown `main`) all carry `failureClass: infrastructure`; bwrap classifies an
  interrupted runner and a bad `result.json` as infrastructure too. Both backends parse the same `result.json`/
  `RunResult.failureClass` field.
- **Informer lag is not a stall.** A suspected missing child is confirmed with the uncached API reader; if it exists the
  item is not stalled. A confirmed missing child is recreated deterministically under the same name in the same round
  (idempotent, preserving the retry scope), never by spending the budget or bumping the round.
- **A review redo set is persisted (`status.unitRedo`).** A human Unit Retry moves the set to the new round and drops
  ready Units outside the retried closure, so finished Units are not re-run; the retried Unit keeps the triggering report
  input. Retrying a ready Unit is refused (engine; 409 on the route). Retry supersedes the stage's open Approval and
  Clarification and failed publication; `reviewApproved` reads only the newest live approval of the stage.
