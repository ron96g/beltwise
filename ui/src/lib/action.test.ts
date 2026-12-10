import assert from "node:assert/strict";
import test from "node:test";

import type { ItemDetail } from "./api.ts";
import { countNeedsHuman, pendingActions, routeLabel } from "./action.ts";

const detail = {
  item: { name: "i", namespace: "d", title: "", phase: "AwaitingApproval", stage: "verdict", round: 2, message: "" },
  workflow: { name: "w", stages: ["analyze", "verdict"], phases: [], gates: [{ stage: "verdict", type: "human-approval", reviews: ["report"], onApprove: "publish", onReject: "analyze" }] },
  runs: [],
  checks: [],
  workspaces: [],
  approvals: [
    { name: "old", phase: "Rejected", stage: "verdict", decision: "reject" },
    { name: "sup", phase: "Superseded", stage: "verdict", superseded: true },
    { name: "open", phase: "Pending", stage: "verdict" },
  ],
  clarifications: [{ name: "q", phase: "Open", stage: "other", questions: ["?"] }],
  outbox: [],
  artifacts: [
    { name: "r1", stage: "analyze", type: "report", format: "markdown", content: "old", createdAt: "2026-01-01T00:00:00Z" },
    { name: "r2", stage: "analyze", type: "report", format: "markdown", content: "new", createdAt: "2026-01-02T00:00:00Z" },
  ],
} as unknown as ItemDetail;

test("the open approval of the current stage is the pending action, with the newest reviewed artifact", () => {
  const actions = pendingActions(detail);
  assert.equal(actions.length, 1);
  const a = actions[0]!;
  assert.equal(a.kind, "approval");
  if (a?.kind === "approval") {
    assert.equal(a.approval.name, "open");
    assert.equal(a.gate?.onReject, "analyze");
    assert.deepEqual(a.artifacts.map((x) => x.name), ["r2"]);
  }
});

test("items waiting for a human are counted; routes are labelled", () => {
  assert.equal(countNeedsHuman([{ phase: "AwaitingApproval" }, { phase: "Blocked" }, { phase: "Running" }]), 2);
  assert.equal(routeLabel("publish"), "goes to “publish”");
  assert.equal(routeLabel(undefined), "ends the workflow");
});

test("AC-M30-5: the compare link is derived from the pull request URL", async () => {
  const { compareURL } = await import("./api.ts");
  assert.equal(compareURL("https://github.com/telekom/controlplane/pull/887", "bbe4e71", "9d0cb19"),
    "https://github.com/telekom/controlplane/compare/bbe4e71...9d0cb19");
  assert.equal(compareURL("https://example.test/issues/2", "a", "b"), undefined);
});
