import assert from "node:assert/strict";
import test from "node:test";

import { classifyProviderError, RETRY_AFTER_TRANSIENT_MAX_MS } from "./provider-error.ts";

// AC-C5-4: a provider error is classified terminal (the run stops and surfaces) or transient (retried in the pod,
// ADR-0201) from the proxy's 502 body, which carries the provider's own status and Retry-After (ADR-0125). Anything
// unclassifiable is terminal, so a run never loops.
test("AC-C5-4: classifyProviderError tells a terminal provider error from a transient blip", () => {
  // The proxy's shape: a 502 whose body carries the provider's 402 and message.
  const terminal = classifyProviderError({
    status: 502,
    message: "model provider https://openrouter.ai/api/v1 returned 402: insufficient credits",
    response: {
      body: JSON.stringify({
        error: { type: "upstream_error", status: 402, message: "model provider returned 402: insufficient credits" },
      }),
    },
  });
  assert.equal(terminal.transient, false);
  assert.equal(terminal.failureClass, "infrastructure");
  assert.match(terminal.message, /insufficient credits/);

  // A 429 wrapped as the proxy's 502 with a short Retry-After is a transient blip: the run retries it in the pod.
  const blip = classifyProviderError({
    status: 502,
    response: { body: JSON.stringify({ error: { status: 429, message: "rate limited" } }) },
    retryAfterMs: 3000,
  });
  assert.equal(blip.transient, true);
  assert.equal(blip.retryAfterMs, 3000);

  // A 429 with no Retry-After is a transient blip too (a momentary rate limit).
  const noWait = classifyProviderError({
    response: { body: JSON.stringify({ error: { status: 429, message: "slow down" } }) },
  });
  assert.equal(noWait.transient, true);

  // A 429 whose Retry-After exceeds the cap is a quota/credits exhaustion, not a blip: the run stops (ADR-0201).
  const quota = classifyProviderError({
    response: { body: JSON.stringify({ error: { status: 429, message: "quota exceeded" } }) },
    retryAfterMs: RETRY_AFTER_TRANSIENT_MAX_MS + 1,
  });
  assert.equal(quota.transient, false);
  assert.match(quota.message, /quota exceeded/);

  // A 401/403 is terminal too.
  assert.equal(classifyProviderError({ status: 401, message: "unauthorized" }).transient, false);
  assert.equal(classifyProviderError({ status: 403, message: "forbidden" }).transient, false);

  // A bare 5xx with no body is a transient blip (the provider itself failed).
  assert.equal(classifyProviderError({ status: 503, message: "unavailable" }).transient, true);

  // A failure that cannot be classified is terminal — failing loudly beats looping.
  assert.equal(classifyProviderError({ message: "something went wrong" }).transient, false);
  assert.equal(classifyProviderError({ message: "something went wrong" }).message, "something went wrong");
});
