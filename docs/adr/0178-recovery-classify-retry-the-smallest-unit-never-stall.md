# ADR-0178: Recovery — classify why work stopped, retry the smallest unit, never stall

- **Status:** Accepted (design; implemented as item C29)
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
