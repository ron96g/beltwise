// Unit test for the item-detail panel registry (M20, ADR-0112 §3, ADR-0100). It proves AC-M20-1 at the pure level: the
// capability derivation and the selection are functions of the API data, so the browser test can be thin.

import assert from "node:assert/strict";
import test from "node:test";

import type { ItemDetail } from "./api.ts";
import { itemCapabilities, itemPanels } from "./panels.ts";

const base: ItemDetail = {
  item: { name: "item-1", namespace: "default", title: "t", phase: "Running", stage: "implement", round: 1, message: "" },
  runs: [{ name: "item-1-implement-r1", phase: "Succeeded", stage: "implement", step: "edit" }],
  checks: [],
  workspaces: [],
  approvals: [],
  clarifications: [],
  outbox: [],
};

// AC-M20-1: the panel registry is capability-gated — a panel is selected only when the item's workflow/status has the
// capability it requires, derived from the API data.
test("AC-M20-1: the panel registry selects a panel only when the item has its capability", () => {
  // A plan artifact, a Units ledger and runs: planning, Units and metrics — but no checks and no verification stage.
  const planning: ItemDetail = {
    ...base,
    workflow: { name: "w", stages: ["plan", "implement"], phases: [{ name: "p", stages: ["plan"] }] },
    artifacts: [{ name: "a1", stage: "plan", type: "implementation-plan", format: "json", content: "{}" }],
    units: { enabled: true, total: 1, ready: 0, units: [{ id: "u1", title: "t", state: "pending" }] },
  };
  assert.deepEqual(
    itemPanels(planning).map((p) => p.id),
    ["unit-progress", "item-metrics"],
  );
  assert.ok(itemCapabilities(planning).has("planning"));
  assert.ok(!itemCapabilities(planning).has("checks"));

  // Checks and a verification stage: checks and verification — but no plan and no Units.
  const verifying: ItemDetail = {
    ...base,
    workflow: { name: "w", stages: ["implement", "code-review"], phases: [{ name: "v", stages: ["code-review"] }] },
    checks: [{ name: "c1", phase: "Succeeded", check: "unit-tests", commit: "abc", result: "pass" }],
  };
  assert.deepEqual(
    itemPanels(verifying).map((p) => p.id),
    ["verification", "checks", "item-metrics"],
  );

  // An item with nothing produced shows no panel at all.
  assert.deepEqual(itemPanels({ ...base, runs: [] }), []);
});
