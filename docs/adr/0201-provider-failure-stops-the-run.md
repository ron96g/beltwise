# ADR-0201: A provider failure stops the run; a transient blip is retried in the pod

- **Status:** Accepted
- **Date:** 2026-12-06
- **Supersedes:** ADR-0125 §2 (a transient provider error paused the run through the control plane's
  `RunWaiting`/`retryAfterMs` seam, ADR-0031)
- **Builds on:** ADR-0125 §1 (the proxy caps the output) and §2's intent (a provider error is surfaced), ADR-0118 §2
  (the run loop ends deterministically), ADR-0178 (never stall), rules 14, 19

## Context

ADR-0125 §2 made a **terminal** provider error fail the run and a **transient** one (408/425/429/5xx) **pause** it
through the control plane's `RunWaiting`/`retryAfterMs` seam (ADR-0031), carrying the provider's `Retry-After`. Two
things went wrong live (`controlplane-pull-requests-665`):

1. **The pause never resumed.** The runner exits on a `waiting` result; on the next reconcile the backend reattaches to
   the existing pod / run directory and `Poll` returns the stored `waiting` result again, so the run is never
   re-executed. The `waiting` seam was terminal in practice — a silent, permanent stall (ADR-0178 forbids exactly this).
2. **The `Retry-After` was unbounded.** GitHub Copilot answered a quota exhaustion with `429` and a `Retry-After` of
   ~25 days; the controller requeued for exactly that (`agentrun_controller.go`), so the item waited weeks. (OpenCode
   caps its own retry at 15 minutes; the factory did not.)

So the transient pause neither recovered nor stopped visibly: it did the worst of both.

## Decision

### 1. A provider failure ends the run; it never pauses

A failed model call is a run **outcome**. The data plane never reports a `waiting` state: a provider failure ends the
run as `failed` with the provider's own message, so the item stops and surfaces (rule 19). The control plane's
`RunWaiting`/`retryAfterMs` seam is removed, along with the `waiting` boundary status, the `RetryAfterMs` result field
and the controller's requeue path.

### 2. A transient blip is retried in the pod, bounded

A **transient** failure — a 5xx, or a 429 whose `Retry-After` is short or absent — is retried **inside the run**, in
OpenCode's `retry` hook, up to a bounded number of attempts (`MAX_TRANSIENT_ATTEMPTS`, 3 — at most three retries after
the first call), with a backoff that honours the provider's `Retry-After` (capped). The run keeps its session and
context; only a persistent blip ends it.

A **terminal** failure ends the run at once:

- 401/402/403 (auth/payment);
- a 429 whose `Retry-After` exceeds a cap (`RETRY_AFTER_TRANSIENT_MAX_MS`, 60 s) — a quota/credits exhaustion, not a
  rate limit;
- anything unclassifiable — including a failure with no HTTP status at all (a network error to the proxy): the proxy is
  local, so a status-less failure is not a provider blip, and failing loudly beats looping.

### 3. The classification is by status and `Retry-After`

`classifyProviderError` (a pure function, `dataplane/src/runner/opencode/provider-error.ts`) tells the two apart from
the proxy's 502 body (which carries the provider's own status and message) and the provider's `Retry-After`. The
`Retry-After` magnitude is what distinguishes a momentary rate limit from a quota reset.

## Consequences

- A quota exhaustion **stops** the item with the provider's message (e.g. "... 429: quota exceeded") on the run's
  status and its `Ready` condition; a human adds credits, configures another provider, or waits, then restarts. It
  never waits silently or for weeks.
- A provider blip costs a few in-pod retries with backoff and the run continues — no re-run, no lost context.
- Less machinery: the `waiting` status, `retryAfterMs` on the boundary, the runtime's `RunWaiting`/`RetryAfterMs` types,
  the `Waiting` AgentRun phase, and the controller's requeue path are gone.
- **Failure class is a seam.** A provider failure reaches the controller as an ordinary `RunFailed`, i.e. an *agent*
  failure; the result carries no class. Once C29 (ADR-0178) lands, a provider quota/auth failure should be classed
  `human` (Blocked: add credits or switch provider) or `infrastructure`, so it does not consume agent attempts. Noted,
  not built.
- **No automatic failover to another provider** — deliberately deferred. ADR-0181's candidate pool and
  `AgentRun.status.model` are the seam if it is ever needed; a quota exhaustion is expected to be rare, so the factory
  stops and asks rather than re-selecting.

## Alternatives

- **Fix the `waiting` resume** (re-execute a paused run on requeue). More machinery, and it still needs a `Retry-After`
  cap; rejected — §2 was only ever a latency optimisation over the recorded-output check (ADR-0176 §2).
- **Automatic failover across providers** (re-select a different candidate and re-run). Deferred as over-engineering
  for a rare case; the pool and `run.status.model` are the seam.
- **Let OpenCode retry transient errors with no factory bound.** ADR-0125 rejected this because the exhaustion point
  was OpenCode's schedule, not a seam the factory controls. The `retry` hook now exposes `attempt` and a `decision`, so
  the factory bounds the retries explicitly.
