// Acceptance tests for a readable items list (ADR-0192). Registry: acceptance/criteria.yaml (AC-M41-1..4).
import assert from "node:assert/strict";
import test from "node:test";
import { AppRouterContext } from "next/dist/shared/lib/app-router-context.shared-runtime";
import { createElement as h } from "react";

import { ItemsList } from "../../src/components/ItemsList.tsx";
import type { ItemSummary } from "../../src/lib/api.ts";
import { shortMessage } from "../../src/lib/view.ts";
import { renderInProvider } from "./support.ts";

const router = { push() {}, replace() {}, refresh() {}, back() {}, forward() {}, prefetch() {} };
const LONG = "agent run x-implement-r3 failed: mirror /var/lib/factory/mirrors/org/repo.git could not fetch refs/factory/x-implement-r3 (exit status 128) after several attempts";
const items: ItemSummary[] = [
  { name: "x", namespace: "default", title: "A failing item", phase: "Failed", stage: "review-verdict", round: 1, message: LONG,
    workflowRef: { name: "factory-plan" }, lastCheck: { name: "unit-tests", result: "fail", evidenceRef: "x-verify-r123" } },
  { name: "y", namespace: "default", title: "Waiting", phase: "AwaitingApproval", stage: "plan", round: 1, message: "waiting for a human decision" },
];
const html = () => renderInProvider(h(AppRouterContext.Provider, { value: router as never }, h(ItemsList, { items })));

test("AC-M41-1: a long message is one truncated line with its first clause, the full text on hover, red on failure", () => {
  assert.equal(shortMessage(LONG), "agent run x-implement-r3 failed");
  assert.equal(shortMessage("short: one"), "short: one");
  const out = html();
  assert.match(out, /data-item-message[^>]*>agent run x-implement-r3 failed</);
  assert.ok(out.includes(`title="${LONG}"`), "full message in the title attribute");
  assert.match(out, /mantine-Text-root[^"]*"[^>]*data-truncate="end"|data-truncate="end"/);
  assert.match(out, /--text-color:var\(--mantine-color-red-text\)|color-red/);
});

test("AC-M41-2: the phase badge is whole and Action required is a labelled icon badge", () => {
  const out = html();
  assert.match(out, />AwaitingApproval</);
  assert.match(out, /data-action-required-badge[^>]*aria-label="Action required"|aria-label="Action required"[^>]*data-action-required-badge/);
  assert.doesNotMatch(out, />Action required</);
});

test("AC-M41-3: evidence is a coloured chip with the detail in its title", () => {
  const out = html();
  assert.match(out, /title="unit-tests: fail \(evidence x-verify-r123\)"/);
  assert.match(out, /data-evidence-chip[^>]*>(<[^>]+>)*unit-tests: fail</);
  assert.match(out, /No check yet/);
});

test("AC-M41-4: stage and workflow never wrap and the title is clamped to two lines", () => {
  const out = html();
  assert.match(out, /white-space:nowrap[^>]*>review-verdict</);
  assert.match(out, /white-space:nowrap[^>]*>factory-plan</);
  assert.match(out, /data-item-title[^>]*title="A failing item"|title="A failing item"[^>]*data-item-title/);
  assert.match(out, /data-line-clamp="true"|line-clamp/);
});
