import assert from "node:assert/strict";
import { test } from "node:test";

import type { ItemDetail } from "./api";
import { blockedState } from "./blocked";
import { nowLines } from "./now";
import { downgradeLabel, downgradeOf, itemResult } from "./result";

const item = (phase: string, message = "") => ({ name: "i", phase, stage: "publish-review", message }) as ItemDetail["item"];

test("a failed publication names the readable first line, keeps the raw details and the restart stage", () => {
  const b = blockedState({
    item: item("Blocked", "publication x failed"),
    clarifications: [],
    outbox: [{ name: "m", phase: "Failed", action: "publish-pr-review", attempts: 1, lastError: "GitHub refused it (HTTP 422): own PR\nresponse: {}" }],
  });
  assert.equal(b?.cause, "publication");
  assert.equal(b?.reason, "Publication failed: GitHub refused it (HTTP 422): own PR");
  assert.match(b?.details ?? "", /response: \{\}/);
  assert.match(b?.remedy ?? "", /restart from “publish-review”/);
});

test("no clarification wording unless one is open at the stage", () => {
  const lines = nowLines({ item: item("Blocked", "a loop used all attempts"), activity: [], clarifications: [], outbox: [] }, null);
  assert.ok(lines.every((l) => !/answer|clarification/i.test(l.text)), JSON.stringify(lines));
  const open = nowLines({ item: item("Blocked"), clarifications: [{ name: "c", phase: "Open", stage: "publish-review" }] }, null);
  assert.match(open[0]!.text, /answers/);
});

test("the result is the approved gate's covered artifacts, the final one first", () => {
  const detail = {
    workflow: { name: "w", stages: ["analyze", "gate", "publish"], gates: [{ stage: "gate", type: "human-approval", reviews: ["notes", "report"] }] },
    approvals: [{ name: "a", phase: "Approved", stage: "gate", decision: "approve" }],
    artifacts: [
      { name: "n", stage: "analyze", type: "notes", format: "markdown", content: "" },
      { name: "r", stage: "analyze", type: "report", format: "json", content: "{}" },
    ],
  } as unknown as ItemDetail;
  assert.deepEqual(itemResult(detail)?.artifacts.map((a) => a.name), ["r", "n"]);
  assert.equal(itemResult({ ...detail, approvals: [{ name: "a", phase: "Pending", stage: "gate" }] }), undefined);
});

test("a downgraded publication says how it was posted", () => {
  const d = downgradeOf({ name: "m", phase: "Delivered", action: "x", attempts: 1, result: { factoryDowngrade: { requestedEvent: "REQUEST_CHANGES", postedEvent: "COMMENT", reason: "own-pull-request" } } });
  assert.equal(d && downgradeLabel(d), "posted as a comment (own pull request)");
});

test("AC-F1-3: a downgrade recorded in the neutral vocabulary reads the same", () => {
  const d = downgradeOf({ name: "m", phase: "Delivered", action: "x", attempts: 1, result: { factoryDowngrade: { requestedEvent: "request-changes", postedEvent: "comment", reason: "own-pull-request" } } });
  assert.equal(d && downgradeLabel(d), "posted as a comment (own pull request)");
  assert.equal(downgradeLabel({ requestedEvent: "approve", postedEvent: "request-changes", reason: "other" }), "posted as request changes");
});

test("AC-F2-5: a GitLab approval the forge refused reads as approval refused", () => {
  const d = downgradeOf({ name: "m", phase: "Delivered", action: "x", attempts: 1, result: { factoryDowngrade: { requestedEvent: "approve", postedEvent: "comment", reason: "approval-refused" } } });
  assert.equal(d && downgradeLabel(d), "posted as a comment (approval refused)");
});

test("a superseded failed publication is never the reason; the one the message names wins", () => {
  const old = { name: "old", phase: "Failed", action: "publish-pr-review", attempts: 1, lastError: "old failure", superseded: true };
  const other = blockedState({ item: item("Blocked", "the loop on check failed used all 3 attempt(s)"), outbox: [old] });
  assert.equal(other?.cause, "other");
  assert.equal(other?.reason, "the loop on check failed used all 3 attempt(s)");
  const a = { name: "a", phase: "Failed", action: "x", attempts: 1, lastError: "a failed" };
  const b = { name: "b", phase: "Failed", action: "y", attempts: 1, lastError: "b failed" };
  const named = blockedState({ item: item("Blocked", "publication b (y) failed: b failed"), outbox: [old, a, b] });
  assert.equal(named?.reason, "Publication failed: b failed");
});
