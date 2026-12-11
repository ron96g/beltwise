// Acceptance tests for follow-up items in the console (ADR-0221).
// Registry: acceptance/criteria.yaml (AC-B2-7).
import assert from "node:assert/strict";
import test from "node:test";
import { AppRouterContext } from "next/dist/shared/lib/app-router-context.shared-runtime";
import { createElement as h, type ReactElement } from "react";

import { POST, isFollowUpPath } from "../../src/app/api/ui/[...path]/route.ts";
import { CreateFollowUpButton, ItemLineage, canFollowUp } from "../../src/components/ItemLineage.tsx";
import { followUpPath, type ItemSummary } from "../../src/lib/api.ts";
import { renderInProvider } from "./support.ts";

const router = { push() {}, replace() {}, refresh() {}, back() {}, forward() {}, prefetch() {} };
const render = (el: ReactElement) => renderInProvider(h(AppRouterContext.Provider, { value: router as never }, el));
const item = (over: Partial<ItemSummary>): ItemSummary => ({ name: "review-12", namespace: "default", title: "t", phase: "Done", stage: "", round: 1, message: "", ...over });

test("AC-B2-7: Create follow-up is offered on a reviewed change request, posts through exactly the follow-up path, and the header links origin and follow-ups", async () => {
  const reviewed = item({ externalRef: { id: "12" }, repositoryRefs: [{ name: "app" }] });
  assert.equal(canFollowUp(reviewed), true);
  assert.equal(canFollowUp(item({ repositoryRefs: [{ name: "app" }] })), false);
  assert.match(render(h(CreateFollowUpButton, { item: reviewed })), /Create follow-up/);
  assert.doesNotMatch(render(h(CreateFollowUpButton, { item: item({}) })), /Create follow-up/);
  assert.equal(followUpPath("review 12"), "/api/ui/api/v1/workitems/review%2012/follow-ups");

  // The proxy forwards exactly the follow-up shape; neighbours stay 404.
  assert.equal(isFollowUpPath(["api", "v1", "workitems", "review-12", "follow-ups"]), true);
  assert.equal(isFollowUpPath(["api", "v1", "workitems", "review-12", "follow-ups", "x"]), false);
  assert.equal(isFollowUpPath(["api", "v1", "workitems", "", "follow-ups"]), false);
  const real = globalThis.fetch;
  const seen: string[] = [];
  globalThis.fetch = (async (url: URL | string, init?: RequestInit) => {
    seen.push(`${init?.method} ${String(url)}`);
    return new Response(JSON.stringify({ name: "fu-1" }), { status: 201, headers: { "content-type": "application/json" } });
  }) as typeof fetch;
  try {
    const path = ["api", "v1", "workitems", "review-12", "follow-ups"];
    const res = await POST(new Request("http://console/x", { method: "POST", body: "{}" }), { params: Promise.resolve({ path }) });
    assert.equal(res.status, 201);
    assert.match(seen[0] ?? "", /^POST .*\/api\/v1\/workitems\/review-12\/follow-ups$/);
    const other = await POST(new Request("http://console/x", { method: "POST", body: "{}" }), {
      params: Promise.resolve({ path: ["api", "v1", "workitems", "review-12", "follow-up"] }),
    });
    assert.equal(other.status, 404);
  } finally {
    globalThis.fetch = real;
  }

  const origin = render(h(ItemLineage, { item: item({}), followUps: [{ name: "fu-1", title: "Fix", phase: "Running" }] }));
  assert.match(origin, /Follow-ups:/);
  assert.match(origin, /href="\/items\/fu-1"/);
  const fu = render(h(ItemLineage, { item: item({ name: "fu-1", origin: { name: "review-12" } }), followUps: [] }));
  assert.match(fu, /Follow-up of/);
  assert.match(fu, /href="\/items\/review-12"/);
});
