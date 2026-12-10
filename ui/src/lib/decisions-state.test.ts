import assert from "node:assert/strict";
import test from "node:test";

import type { DecisionQuestion, ItemDetail } from "./api.ts";
import { givenAnswers, needsRestartToAnswer, progressLine } from "./decisions-state.ts";

const sheet: DecisionQuestion[] = [
  { id: "D1", question: "a?", options: ["x", "y"], required: true },
  { id: "D2", question: "b?", options: ["x", "y"], required: true },
  { id: "D3", question: "c?", options: ["x", "y"] },
  { id: "D4", question: "d?", options: ["x", "y"] },
];

const base = (over: Partial<ItemDetail>): ItemDetail =>
  ({
    item: { name: "i", namespace: "d", title: "", phase: "Failed", stage: "spec-review", round: 4, message: "" },
    workflow: { name: "w", stages: ["classify", "plan", "spec-review"], phases: [] },
    runs: [],
    checks: [],
    workspaces: [],
    approvals: [],
    clarifications: [],
    outbox: [],
    ...over,
  }) as ItemDetail;

test("AC-M28-9: progress, answers and the restart hint for a plan without a decisions Clarification", () => {
  assert.equal(progressLine(sheet, {}), "0 of 4 decided · 2 required open");
  const answered = givenAnswers([
    { name: "c1", phase: "Answered", stage: "plan", decisions: sheet, decisionAnswers: [{ decisionId: "D1", choice: "x" }], answeredBy: "console", createdAt: "1" },
    { name: "c0", phase: "Answered", stage: "plan", superseded: true, decisions: sheet, decisionAnswers: [{ decisionId: "D2", choice: "y" }] },
  ]);
  assert.deepEqual(Object.keys(answered), ["D1"]);
  assert.equal(progressLine(sheet, answered), "1 of 4 decided · 1 required open");
  // ADR-0149: decisions already in the ledger count as decided.
  assert.equal(progressLine(sheet.slice(0, 1), {}, 4), "4 of 5 decided · 1 required open");

  // Planned before decision Clarifications existed and now past the plan stage (or Failed): offer a restart.
  assert.equal(needsRestartToAnswer(base({}), "plan", sheet), true);
  assert.equal(needsRestartToAnswer(base({ item: { ...base({}).item, phase: "Running", stage: "classify" } }), "plan", sheet), false);
  // A decisions Clarification exists: answer it instead.
  assert.equal(
    needsRestartToAnswer(base({ clarifications: [{ name: "c", phase: "Open", stage: "plan", decisions: sheet }] }), "plan", sheet),
    false,
  );
  // No required decision open: nothing to do.
  assert.equal(needsRestartToAnswer(base({}), "plan", sheet.filter((d) => !d.required)), false);
});
