# ADR-0125: The proxy caps the output and a provider error fails the run

- **Status:** Accepted; **§2's transient pause superseded by ADR-0201** (a transient provider error is retried in the
  pod, bounded, and the `RunWaiting`/`retryAfterMs` seam was removed — it could not resume)
- **Date:** 2026-11-29
- **Extends:** ADR-0080 §4 (the model proxy is the authoritative control point), ADR-0120 §1 (the real provider upstream), ADR-0031 (quota waits)
- **Relates to:** ADR-0118 §2 (the run loop ends deterministically)

## Context

The factory ran a real provider for the first time and two failure modes surfaced, both consequences of the proxy
forwarding whatever the client sent:

1. **The output was unbounded.** OpenCode's OpenAI-compatible provider asked the model for its **maximum** output
   (65536 tokens) on every call. The proxy forwarded that verbatim. A key that cannot cover the model's maximum then
   rejects the request — `402 "You requested up to 65536 tokens, but can only afford 24812"` — and **every** call in a
   run fails. An agent step never needs 65k output tokens; the request was larger than the work.
2. **A provider error looped.** When the proxy answered 502 (the provider's error), the OpenCode host did not treat it
   as a run failure: OpenCode's own retry/continue path kept the session going, and the host's loop counted steps until
   its budget — a **99-step burn** of failing model calls — before ending with a misleading "reached its step budget"
   message that never named the provider's error. The failure was invisible on the item.

Both are the proxy's job to fix: ADR-0080 §4 already makes the proxy the authoritative control point for a run's model
access, so a bounded output and a clear provider failure belong there — not in the provider's definition, and not left
to the runtime.

## Decision

### 1. The proxy caps the output tokens it forwards (rule 14, rule 17)

`ModelProxy.MaxOutputTokens` caps the output-token field of every forwarded request. It defaults to **8192**
(`DefaultMaxOutputTokens`), configurable through `--max-output-tokens` / `FACTORY_MAX_OUTPUT_TOKENS` (a process flag,
not a provider field: the cap is a factory policy, the same for every provider). The proxy:

- **caps** a request that asked for more than the cap (a client asking for 65536 gets the cap);
- **leaves** a request below the cap as asked;
- **sets** the field when the client omitted it, so the upstream always has a bound;
- bounds **whichever field the client sent** — `max_tokens` or OpenCode's `max_completion_tokens` (its OpenAI-compatible
  provider chooses the latter for a generic base URL) — so a client can never raise the request above the cap.

The applied value is recorded in the **observed** transcript entry for the call (`summarize` includes `max_tokens`), so
the cap is visible where the factory's own record is (rule 14). The proxy stays strictly model-shaped (ADR-0080 §4).

### 2. A provider error is surfaced, and it fails the run (rule 19, ADR-0031)

> **Amended by ADR-0201.** The transient branch below no longer pauses through `RunWaiting`/`retryAfterMs` (the seam
> could not resume and honoured an unbounded `Retry-After`): a transient provider error is retried in the pod, bounded,
> and a terminal one still fails the run. The cap (§1) and the surfacing of the provider's message are unchanged.

The proxy answers a provider failure with its own **502** whose JSON body carries the **provider's** status and message
(`{"error":{"type":"upstream_error","status":402,"message":"..."}}`) and forwards the provider's `Retry-After` when it
sent one. The provider's status is in the body because the HTTP status the runtime sees is the factory's 502 (the
factory's model endpoint failed); the key never appears (rule 16).

The data plane treats a failed model call as a **run outcome**, not a retry the loop rides out. The OpenCode host
registers the SDK's `retry` hook — its own decision point — and, on any error from the factory's provider, classifies
it (`classifyProviderError`) and **overrides the decision to stop**:

- a **terminal** error (401/402/403, or anything unclassifiable) **fails the run immediately** with the provider's
  message, so the run ends at once and the message reaches `AgentRun.status.message` and its condition;
- a **transient** error (408/425/429/5xx) **pauses** the run through the existing `RunWaiting`/`retryAfterMs` seam
  (ADR-0031), carrying the provider's `retry-after` when it gave one, so the control plane requeues it.

The run never loops to its step budget on a provider failure, and the provider's own message is what the item shows.

## Consequences

- A run's model calls are affordable and predictable: one step asks for at most the cap, whatever the model's maximum.
- A provider failure is visible and prompt: a 402 ends the run with the provider's message instead of burning the
  step budget; a 429 pauses it for the provider's retry-after.
- The classification is a pure function (`dataplane/src/runner/opencode/provider-error.ts`), testable without OpenCode.
- The cap is a process flag, so it is the same for every provider; a future per-provider or per-agent cap is a new
  decision (the seam is `ModelProxy.MaxOutputTokens`).

## Alternatives considered

- **Cap the output in the provider definition (`ModelProvider`).** Rejected: the cap is a factory policy about how much
  a *run* may ask for, not a property of a vendor's model; and the proxy is the control point ADR-0080 §4 names.
- **Leave `max_tokens` to the client (OpenCode) and configure it there.** Rejected: the runtime is untrusted input
  (rule 19) and the factory must not depend on it to bound cost; the authority is the proxy.
- **Let OpenCode retry a transient error in-process and only fail when retries exhaust.** Rejected for now: the
  exhaustion point is OpenCode's schedule, not a seam the factory controls, and the current failure was exactly a loop
  at that boundary. Pausing through the control plane's `RunWaiting` seam keeps one bounded-retry authority (ADR-0031).
- **Return the provider's own status as the proxy's status.** Rejected: the proxy's endpoint is the factory's; a
  runtime should see the factory's failure (502) with the provider's status in the body, so the two are never confused.
