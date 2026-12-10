import assert from "node:assert/strict";
import test from "node:test";

import type { DecisionQuestion } from "./api.ts";
import { answersPayload, decisionErrors, displayOptions, initialDrafts } from "./decisions.ts";

const sheet: DecisionQuestion[] = [
  { id: "D1", question: "Scope?", options: ["ns", "cluster"], recommendation: "ns", required: true },
  { id: "D2", question: "Metric?", options: ["yes", "no"], recommendation: "yes", required: false },
];

test("AC-M28-5: required decisions start empty, optional ones pre-select the recommendation; validation and payload", () => {
  const drafts = initialDrafts(sheet);
  assert.deepEqual(drafts, { D1: { choice: "", note: "" }, D2: { choice: "yes", note: "" } });
  assert.deepEqual(decisionErrors(sheet, drafts), { D1: "This decision is required." });
  drafts.D1 = { choice: "other", note: "" };
  assert.deepEqual(decisionErrors(sheet, drafts), { D1: "Say what you choose instead." });
  drafts.D1 = { choice: "other", note: " ns + leader " };
  assert.deepEqual(decisionErrors(sheet, drafts), {});
  assert.deepEqual(answersPayload(sheet, drafts), [
    { decisionId: "D1", choice: "other", note: "ns + leader" },
    { decisionId: "D2", choice: "yes" },
  ]);
});

// AC-M28-13: "Other" is offered once, even when a plan lists it as an option (e.g. echoing an earlier "other" answer).
test("AC-M28-13: displayOptions offers Other exactly once", () => {
  assert.deepEqual(displayOptions(["Metadata-only watches", "API reader", "other"]), ["Metadata-only watches", "API reader", "other"]);
  assert.deepEqual(displayOptions(["A", " Other ", "OTHER", "A"]), ["A", "other"]);
});
