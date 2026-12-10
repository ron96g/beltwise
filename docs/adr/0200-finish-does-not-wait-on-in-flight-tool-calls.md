# ADR-0200: `finish` does not wait on in-flight tool calls

- **Status:** Accepted
- **Date:** 2026-12-06
- **Supersedes:** ADR-0176 §1 (the in-flight wait); ADR-0176 §2/§3 stand
- **Builds on:** ADR-0176 (§2, the factory's recorded-output check), ADR-0118 §2 (the `finish` protocol), ADR-0119
  (the tool surface), rules 14, 19

## Context

ADR-0176 §1 made `finish` wait (bounded, 5 minutes by default) for the step's other tool calls, so a `finish` in the
same step as a `publish_artifact` would not overtake it. §2 — `finish` asks the factory (`GET /run/outputs`) which
declared outputs are recorded and returns a missing one as a correction — was the actual guarantee that a run never
finishes over an unrecorded output.

Live (`controlplane-pull-requests-665`, `…-analyze-research-change-r4`): the wait deadlocked the run.

- The agent called a tool named `shell`; OpenCode has no such tool for that agent (`code-researcher` does not declare
  it), so the call was recorded by the host's `execute.before` hook — which marks every non-`finish` call in flight —
  but **never executed**, so `execute.after`, which releases the marker, never fired. OpenCode fires `execute.after`
  only after a tool executes; an unresolvable or denied call produces no such event.
- The leaked marker kept `InFlight` non-idle for the rest of the run. Every `finish` therefore waited the full
  5-minute bound, was corrected ("another tool call of this step is still running"), and the agent called `finish`
  again — a livelock, one 5-minute stall per attempt. The run hit its TTL and the item failed; nothing advanced.

The wait bought only a latency saving (one fewer `finish` correction when a publish shares a step with `finish`); §2
already made the outcome correct. A latency optimisation that can livelock the run is not worth keeping.

## Decision

1. **`finish` is evaluated immediately; it never waits for the step's other tool calls.** A `finish` that races a
   same-step `publish_artifact` is corrected by §2 if the output is not yet recorded, and the agent retries — one
   extra model step in that race, and nothing stalls.
2. **The in-flight tracker is removed**: `dataplane/src/runner/opencode/inflight.ts`, the `finishWaitMs` option, the
   run request's `inflight` field, and the `execute.before`/`execute.after` in-flight marking in the OpenCode SDK
   runtime. ADR-0176 §2 (`GET /run/outputs` + the correction) and §3 (the control-plane backstop) are unchanged and
   remain the guarantee.

## Consequences

- A run can no longer deadlock on a tool call that never completes: `finish` always returns promptly, and the run
  ends deterministically (accepted, corrected, or its step budget reached).
- Cost: when `finish` shares a model step with a still-running `publish_artifact`, it is corrected once and the agent
  re-calls `finish` after the publish lands — one extra model step, no loss of the output.
- Correctness is unchanged: a declared output the factory has not recorded is still never accepted over, and a run
  that ends without one is still an incomplete attempt (ADR-0176 §2/§3).
- `acceptance/criteria.yaml` AC-C28-1 is restated (the host evaluates `finish` immediately; the unrecorded output is
  the correction), and the C28 regression test asserts that contract.

## Alternatives

- **Keep the wait but bound it short and never reject on timeout** — preserves §1 for fast publishes, but keeps a
  mechanism whose only benefit is avoiding one correction, and still pays the bound on every leaked call. Rejected:
  §2 is sufficient.
- **Release the marker when a tool call fails to execute** — there is no OpenCode hook that fires for an unresolvable
  or denied call, so the host cannot observe it. Rejected.
