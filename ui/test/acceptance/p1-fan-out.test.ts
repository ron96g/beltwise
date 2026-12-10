// Acceptance test for the console's fan-out view (ADR-0170 §6).
// Registry: acceptance/criteria.yaml (AC-P1-8).
import assert from "node:assert/strict";
import test from "node:test";
import { AppRouterContext } from "next/dist/shared/lib/app-router-context.shared-runtime";
import { createElement as h } from "react";

import { PrReviewReportView } from "../../src/components/artifacts/PrReviewReport.tsx";
import { StageCards } from "../../src/components/StageCards.tsx";
import type { ItemDetail } from "../../src/lib/api.ts";
import { renderInProvider } from "./support.ts";

const detail: ItemDetail = {
  item: { name: "item-1", namespace: "default", title: "Review", phase: "Running", stage: "analyze", round: 1, message: "" },
  workflow: { name: "pr-review", stages: ["analyze"], phases: [{ name: "construction", stages: ["analyze"] }] },
  stages: [
    {
      name: "analyze",
      phase: "construction",
      state: "active",
      steps: [
        {
          name: "specialist-review",
          branches: [
            { name: "security", agent: "security-reviewer", run: "item-1-analyze-specialist-review-security-r1", phase: "Failed", message: "model unavailable" },
            { name: "design", agent: "design-reviewer", run: "item-1-analyze-specialist-review-design-r1", phase: "Succeeded", findings: 2 },
          ],
        },
        { name: "review-change", agent: "review-judge" },
      ],
    },
  ],
  runs: [],
  checks: [],
  workspaces: [],
  approvals: [],
  clarifications: [],
  outbox: [],
};

test("AC-P1-8: a fan-out step shows its branches, and the judged report its attribution and dropped findings", () => {
  const router = { push() {}, replace() {}, refresh() {}, back() {}, forward() {}, prefetch() {} };
  const html = renderInProvider(
    h(
      AppRouterContext.Provider,
      { value: router as never },
      h(StageCards, { detail, phase: { name: "construction", stages: ["analyze"], status: "active" }, onOpenStage: () => {}, onOpenRun: () => {} }),
    ),
  );
  assert.match(html, /data-fan-out-branches/);
  assert.match(html, /data-branch="security"/);
  assert.match(html, /Inspect branch security/);
  assert.match(html, /model unavailable/);
  assert.match(html, /2 findings/);
  assert.match(html, /security-reviewer/);

  const report = renderInProvider(
    h(PrReviewReportView, {
      value: {
        verdict: "accepted",
        summary: "A change.",
        findings: [{ severity: "non-blocking", path: "a.go", line: 1, message: "merged", raisedBy: [{ branch: "security", findingId: "sec-1" }, { branch: "design", findingId: "des-1" }] }],
        dropped: [{ branch: "design", findingId: "des-2", reason: "duplicate of security/sec-1" }],
      },
    } as never),
  );
  assert.match(report, /data-raised-by/);
  assert.match(report, />security</);
  assert.match(report, /<details data-dropped/);
  assert.match(report, /duplicate of security\/sec-1/);
});
