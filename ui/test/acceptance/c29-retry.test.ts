// Acceptance tests for C29 — recovery: the console's Retry controls and the Now strip's stall line (ADR-0178).
// Registry: acceptance/criteria.yaml (AC-C29-6, AC-C29-7).
import assert from "node:assert/strict";
import test from "node:test";
import { AppRouterContext } from "next/dist/shared/lib/app-router-context.shared-runtime";
import { createElement as h } from "react";

import { POST } from "../../src/app/api/ui/[...path]/route.ts";
import { RetryButton } from "../../src/components/RetryButton.tsx";
import { nowLines } from "../../src/lib/now.ts";
import { retryItem } from "../../src/lib/api.ts";
import { renderInProvider } from "./support.ts";

const split = (p: string) => p.split("/").filter(Boolean);
const router = { push() {}, replace() {}, refresh() {}, back() {}, forward() {}, prefetch() {} };

test("AC-C29-6: the console retries a Unit or failed step through the same-origin route, and the proxy allows exactly it", async () => {
  // The Retry control renders for a Unit and for a failed step.
  const render = (el: ReturnType<typeof h>) =>
    renderInProvider(h(AppRouterContext.Provider, { value: router as never }, el));
  const unitHtml = render(h(RetryButton, { item: "item-1", unit: "u1" }));
  assert.match(unitHtml, /data-retry-button="unit:u1"/);
  assert.match(unitHtml, />Retry</);
  const stepHtml = render(h(RetryButton, { item: "item-1", step: "verify-against-spec" }));
  assert.match(stepHtml, /data-retry-button="step:verify-against-spec"/);

  const original = globalThis.fetch;
  const calls: Array<{ url: string; method?: string; body?: string }> = [];
  globalThis.fetch = (async (url: URL | string, init?: RequestInit) => {
    calls.push({ url: String(url), method: init?.method, body: typeof init?.body === "string" ? init.body : undefined });
    return new Response(JSON.stringify({ id: "r1", unit: "u1" }), { status: 202, headers: { "content-type": "application/json" } });
  }) as typeof fetch;
  try {
    const res = await retryItem("item-1", { unit: "u1" });
    assert.equal(res.id, "r1");
    assert.equal(calls[0]?.url, "/api/ui/api/v1/workitems/item-1/retry");
    assert.equal(calls[0]?.method, "POST");
    assert.equal(calls[0]?.body, '{"unit":"u1"}');

    // The proxy forwards the retry POST, and refuses another shape.
    const ok = await POST(new Request("http://console/api/ui/api/v1/workitems/item-1/retry", { method: "POST", body: '{"step":"c"}' }), {
      params: Promise.resolve({ path: split("api/v1/workitems/item-1/retry") }),
    });
    assert.equal(ok.status, 202);
    assert.match(calls.at(-1)?.url ?? "", /\/api\/v1\/workitems\/item-1\/retry$/);
    const bad = await POST(new Request("http://console/x", { method: "POST", body: "{}" }), {
      params: Promise.resolve({ path: split("api/v1/workitems/item-1/retry/extra") }),
    });
    assert.equal(bad.status, 404);
  } finally {
    globalThis.fetch = original;
  }
});

test("AC-C29-7: the Now strip shows a stall the engine detected and handled", () => {
  const item = { name: "item-1", phase: "Running", message: "" } as never;
  const base = { item, staleAfterSeconds: 300, activity: [] };
  assert.deepEqual(nowLines(base, null).map((l) => l.key), []);
  const lines = nowLines(
    {
      ...base,
      recovery: {
        used: 1,
        stall: { reason: "missing output: verification-report", class: "agent", action: "agent-attempt" },
      },
    },
    null,
  );
  const stalled = lines.find((l) => l.key === "stalled");
  assert.ok(stalled);
  assert.equal(stalled.tone, "waiting");
  assert.match(stalled.text, /stalled \(agent\): missing output: verification-report/);
  assert.match(stalled.text, /agent-attempt/);
});
