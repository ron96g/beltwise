// Acceptance test for the console's approval-policy statements (ADR-0180 §3).
// Registry: acceptance/criteria.yaml (AC-A1-9).
import assert from "node:assert/strict";
import test from "node:test";
import { createElement as h } from "react";

import { ItemDetail } from "../../src/components/ItemDetail.tsx";
import { policyLines } from "../../src/lib/action.ts";
import type { ApprovalSummary, ItemDetail as ItemDetailData } from "../../src/lib/api.ts";
import { renderInProvider } from "./support.ts";

const auto: ApprovalSummary = {
  name: "item-1-ship-r1", phase: "Approved", stage: "ship", decision: "approve", decidedBy: "policy:docs-only",
  policyRefs: ["docs-only"], policyEvaluated: true,
  policy: { name: "docs-only", mode: "enforce", passed: true, signals: [{ name: "changed-paths", result: "pass" }] },
};
const dryRun: ApprovalSummary = {
  name: "a2", phase: "Pending", stage: "ship", policyRefs: ["docs-only", "small"], policyEvaluated: true,
  policy: { name: "docs-only", mode: "dry-run", passed: true, wouldApprove: true },
  policies: [
    { name: "docs-only", mode: "dry-run", passed: true, wouldApprove: true },
    { name: "small", mode: "enforce", passed: false, reason: "changed-paths: terraform/main.tf matches deny terraform/**" },
  ],
};

test("AC-A1-9: the console states auto-approval, a dry-run and why a human is needed", () => {
  assert.deepEqual(policyLines(auto), ["auto-approved by policy docs-only (changed-paths: pass)"]);
  assert.deepEqual(policyLines(dryRun), [
    "policy docs-only would have approved (dry-run)",
    "policy small needs a human: changed-paths: terraform/main.tf matches deny terraform/**",
  ]);
  assert.deepEqual(policyLines({ name: "x", phase: "Pending", stage: "s" }), []);
  assert.deepEqual(
    policyLines({ name: "w", phase: "Pending", stage: "ship", policyRefs: ["docs-checked"], policyWaiting: "docs-checked: checks: check item-1-test-r1 is still running" }),
    ["policy waiting for checks — docs-checked: checks: check item-1-test-r1 is still running"],
  );
  // Once a human decided, a stale waiting reason is not shown.
  assert.deepEqual(
    policyLines({ name: "w", phase: "Rejected", stage: "ship", decision: "reject", decidedBy: "console", policyRefs: ["docs-checked"], policyWaiting: "stale" }),
    [],
  );

  const detail: ItemDetailData = {
    item: { name: "item-1", namespace: "default", title: "T", phase: "Done", stage: "ship", round: 1, message: "" },
    runs: [], checks: [], workspaces: [], approvals: [auto], clarifications: [], outbox: [],
  };
  const html = renderInProvider(h(ItemDetail, { detail }));
  assert.match(html, /auto-approved by policy docs-only/);
});
