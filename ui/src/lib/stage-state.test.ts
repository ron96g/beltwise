// Unit tests for the pure stage-state derivation (ADR-0112 §1).
import assert from "node:assert/strict";
import test from "node:test";

import type { ItemDetail } from "./api";
import { deriveStageState } from "./stage-state";

const detail: ItemDetail = {
  item: {
    name: "item-1",
    namespace: "default",
    title: "Fix the bug",
    phase: "AwaitingApproval",
    stage: "design",
    round: 1,
    message: "waiting for a human decision",
  },
  workflow: {
    name: "factory",
    stages: ["classify", "triage", "design", "implement"],
    phases: [
      { name: "inception", stages: ["classify", "triage"] },
      { name: "construction", stages: ["design", "implement"] },
    ],
  },
  runs: [
    {
      name: "item-1-design-r1",
      phase: "Succeeded",
      stage: "design",
      step: "sketch",
      agentRef: { name: "architect" },
    },
  ],
  checks: [],
  workspaces: [],
  approvals: [],
  clarifications: [],
  outbox: [],
};

test("deriveStageState marks the stage, lists its steps and says what the item waits for", () => {
  const state = deriveStageState(detail, "design");
  assert.equal(state.status, "active");
  assert.equal(state.round, 1);
  assert.deepEqual(state.steps, [{ name: "sketch", agent: "architect", state: "Succeeded" }]);
  assert.equal(state.waitingFor, "Your decision at the approval gate.");

  // A stage before the current one is done; a stage after it is upcoming.
  assert.equal(deriveStageState(detail, "classify").status, "done");
  assert.equal(deriveStageState(detail, "implement").status, "upcoming");

  // A running agent is reported as the thing the item waits for.
  const running: ItemDetail = {
    ...detail,
    item: { ...detail.item, phase: "Running" },
    runs: [{ ...detail.runs[0]!, phase: "Running" }],
  };
  assert.equal(deriveStageState(running, "design").waitingFor, "Agent architect is working on step sketch.");
});
