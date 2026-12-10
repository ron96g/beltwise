// Acceptance test for the item detail (ADR-0106 §1, re-skinned with Mantine in ADR-0108 §5, ADR-0100).
// Registry: acceptance/criteria.yaml (AC-M7-2).
import assert from "node:assert/strict";
import test from "node:test";
import { createElement as h } from "react";

import { ItemDetail } from "../../src/components/ItemDetail.tsx";
import type { ItemDetail as ItemDetailData } from "../../src/lib/api.ts";
import { renderInProvider } from "./support.ts";

const detail: ItemDetailData = {
  item: {
    name: "item-1",
    namespace: "default",
    title: "Fix the flaky test",
    phase: "Running",
    stage: "verify",
    round: 1,
    message: "waiting for the check",
    lastCheck: { name: "unit-tests", result: "pass", evidenceRef: "item-1-verify-r1" },
  },
  runs: [{ name: "item-1-implement-r1", phase: "Succeeded", stage: "implement", step: "edit", result: { outcome: "pass" } }],
  checks: [
    { name: "item-1-verify-r1", phase: "Succeeded", check: "unit-tests", commit: "c0ffee123456", result: "pass" },
  ],
  workspaces: [{ name: "item-1-repo-a", phase: "Ready", repository: "repo-a", baseCommit: "aaaa11112222" }],
  approvals: [{ name: "item-1-approve-r1", phase: "AwaitingApproval", stage: "spec-review" }],
  clarifications: [{ name: "item-1-clarify-r1", phase: "Open", stage: "plan", questions: ["Which repo?"] }],
  outbox: [{ name: "item-1-comment", phase: "Delivered", action: "comment", attempts: 1 }],
};

// AC-M7-2: the item detail renders a panel for each child kind (runs, checks, workspaces, approvals, clarifications,
// outbox), each child with its status, and a link per run to that run's transcript.
test("AC-M7-2: the item detail renders a panel per child kind with statuses and a transcript link per run", () => {
  const html = renderInProvider(h(ItemDetail, { detail }));

  // A panel per child kind.
  for (const heading of ["Runs", "Checks", "Workspaces", "Approvals", "Clarifications", "Outbox"]) {
    assert.match(html, new RegExp(`>${heading}<`), `missing ${heading} panel`);
  }

  // Each child shows its status.
  assert.match(html, /Succeeded/); // the run and the check
  assert.match(html, /Ready/); // the workspace
  assert.match(html, /AwaitingApproval/); // the approval
  assert.match(html, /Open/); // the clarification
  assert.match(html, /Delivered/); // the outbox message

  // The meaningful fields.
  assert.match(html, /unit-tests/); // the check
  assert.match(html, /c0ffee12/); // the short commit
  assert.match(html, /Which repo\?/); // the clarification question

  // A link per run to that run's transcript.
  assert.match(html, /href="\/items\/item-1\?run=item-1-implement-r1"/);

  // An explicit empty state per panel.
  const emptyHtml = renderInProvider(
    h(ItemDetail, {
      detail: { ...detail, runs: [], checks: [], workspaces: [], approvals: [], clarifications: [], outbox: [] },
    }),
  );
  assert.match(emptyHtml, /No runs yet\./);
  assert.match(emptyHtml, /No checks yet\./);
  assert.match(emptyHtml, /No workspaces yet\./);
  assert.match(emptyHtml, /No approvals yet\./);
  assert.match(emptyHtml, /No clarifications yet\./);
  assert.match(emptyHtml, /No outbound effects yet\./);
});
