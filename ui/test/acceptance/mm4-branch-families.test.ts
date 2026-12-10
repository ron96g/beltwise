// Acceptance test for the console's each-family fan-out view (ADR-0207).
// Registry: acceptance/criteria.yaml (AC-MM4-7).
import assert from "node:assert/strict";
import test from "node:test";
import { AppRouterContext } from "next/dist/shared/lib/app-router-context.shared-runtime";
import { createElement as h } from "react";

import { StageCards } from "../../src/components/StageCards.tsx";
import type { ItemDetail } from "../../src/lib/api.ts";
import { renderInProvider } from "./support.ts";

const run = (family: string) => `item-1-analyze-specialist-review-security-${family}-r1`;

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
            {
              name: "security",
              agent: "security-reviewer",
              runs: [
                { family: "anthropic", run: run("anthropic"), phase: "Succeeded", findings: 3 },
                { family: "openai", run: run("openai"), phase: "Failed", message: "model unavailable" },
              ],
            },
          ],
        },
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

test("AC-MM4-7: an each-family branch shows one run per model family", () => {
  const router = { push() {}, replace() {}, refresh() {}, back() {}, forward() {}, prefetch() {} };
  const html = renderInProvider(
    h(
      AppRouterContext.Provider,
      { value: router as never },
      h(StageCards, { detail, phase: { name: "construction", stages: ["analyze"], status: "active" }, onOpenStage: () => {}, onOpenRun: () => {} }),
    ),
  );
  assert.match(html, /data-branch="security"/);
  assert.match(html, /data-branch-families/);
  assert.match(html, /data-branch-family="anthropic"/);
  assert.match(html, /data-branch-family="openai"/);
  assert.match(html, /Inspect branch security on openai/);
  assert.match(html, /3 findings/);
  assert.match(html, /model unavailable/);
});
