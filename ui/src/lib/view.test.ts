import assert from "node:assert/strict";
import test from "node:test";

import { filterItems, groupTranscript, phaseTone, resultTone, summariseCheck } from "./view";

test("phaseTone maps every lifecycle phase to a tone", () => {
  assert.equal(phaseTone("Done"), "success");
  assert.equal(phaseTone("Succeeded"), "success");
  assert.equal(phaseTone("Ready"), "success");
  assert.equal(phaseTone("Running"), "info");
  assert.equal(phaseTone("AwaitingApproval"), "warning");
  assert.equal(phaseTone("Open"), "warning");
  assert.equal(phaseTone("Failed"), "danger");
  assert.equal(phaseTone("Rejected"), "danger");
  assert.equal(phaseTone("something-else"), "neutral");
});

test("summariseCheck renders the evidence line", () => {
  assert.equal(summariseCheck(undefined), "No check yet");
  assert.equal(
    summariseCheck({ name: "unit-tests", result: "pass", evidenceRef: "item-1-verify-r1" }),
    "unit-tests: pass (evidence item-1-verify-r1)",
  );
  assert.equal(summariseCheck({ name: "lint", result: "fail" }), "lint: fail");
});

test("resultTone maps a check result to a tone", () => {
  assert.equal(resultTone("pass"), "success");
  assert.equal(resultTone("fail"), "danger");
  assert.equal(resultTone("pending"), "neutral");
});

test("filterItems narrows by title, name, phase, stage and message", () => {
  const items = [
    { name: "item-1", namespace: "default", title: "Fix the flaky test", phase: "Running", stage: "verify", round: 1, message: "waiting" },
    { name: "item-2", namespace: "default", title: "Add dark mode", phase: "Done", stage: "done", round: 2, message: "shipped" },
  ];
  assert.deepEqual(
    filterItems(items, "flaky").map((i) => i.name),
    ["item-1"],
  );
  assert.deepEqual(
    filterItems(items, "done").map((i) => i.name),
    ["item-2"],
  );
  assert.deepEqual(
    filterItems(items, "").map((i) => i.name),
    ["item-1", "item-2"],
  );
  assert.deepEqual(filterItems(items, "nope"), []);
});

test("groupTranscript keeps observed and reported apart, each in sequence order", () => {
  const groups = groupTranscript({
    run: "run-1",
    observed: [
      { seq: 2, role: "tool:read_file", content: "second observed" },
      { seq: 1, role: "model", content: "first observed" },
    ],
    reported: [
      { seq: 2, role: "assistant", content: "second reported" },
      { seq: 1, role: "assistant", content: "first reported" },
    ],
  });
  assert.deepEqual(
    groups.observed.map((e) => e.content),
    ["first observed", "second observed"],
  );
  assert.deepEqual(
    groups.reported.map((e) => e.content),
    ["first reported", "second reported"],
  );
});
