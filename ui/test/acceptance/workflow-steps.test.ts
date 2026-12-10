// Acceptance test for the item detail's workflow steps (ADR-0108 §4, ADR-0100).
// Registry: acceptance/criteria.yaml (AC-M9-3).
import assert from "node:assert/strict";
import test from "node:test";
import { createElement as h } from "react";

import { ItemDetail } from "../../src/components/ItemDetail.tsx";
import type { ItemDetail as ItemDetailData } from "../../src/lib/api.ts";
import { workflowSteps } from "../../src/lib/workflow.ts";
import { renderInProvider } from "./support.ts";

const detail: ItemDetailData = {
  item: {
    name: "item-1",
    namespace: "default",
    title: "Fix the flaky test",
    phase: "Running",
    stage: "implement",
    round: 1,
    message: "the developer is working",
  },
  workflow: {
    name: "factory-plan",
    stages: ["classify", "triage", "design", "implement", "code-review"],
    phases: [
      { name: "plan", stages: ["classify", "triage", "design"] },
      { name: "build", stages: ["implement", "code-review"] },
    ],
  },
  runs: [],
  checks: [],
  workspaces: [],
  approvals: [],
  clarifications: [],
  outbox: [],
};

// AC-M9-3: the item detail renders the item's workflow stages in order, each marked done, active or upcoming, with the
// item's current phase and stage.
test("AC-M9-3: the item detail renders the workflow stages in order, marked done/active/upcoming", () => {
  const html = renderInProvider(h(ItemDetail, { detail }));

  // The stages render in declaration order, each with its mark (parsed from the workflow-steps card rows).
  const stepsHtml = html.slice(html.indexOf("Workflow steps"));
  const stages = ["classify", "triage", "design", "implement", "code-review"].join("|");
  const rows = [...stepsHtml.matchAll(new RegExp(`data-status="(done|active|upcoming)"[\\s\\S]*?>(${stages})<`, "g"))];
  assert.deepEqual(
    rows.map((r) => r[2]),
    ["classify", "triage", "design", "implement", "code-review"],
    "workflow stages are not in order",
  );
  assert.deepEqual(
    rows.map((r) => r[1]),
    ["done", "done", "done", "active", "upcoming"],
    "workflow stage marks are wrong",
  );

  // Each stage is marked: the three before the current stage are done, the current is active, the rest upcoming.
  assert.equal((html.match(/data-status="done"/g) ?? []).length, 3);
  assert.equal((html.match(/data-status="active"/g) ?? []).length, 1);
  assert.equal((html.match(/data-status="upcoming"/g) ?? []).length, 1);

  // The item's current phase and stage are shown.
  assert.match(html, /Running/); // the phase
  assert.match(html, /implement/); // the current stage (also the active step)

  // The pure helper behind the marks: an item that is Done marks every stage done; a stage outside the workflow marks
  // no stage active.
  assert.deepEqual(
    workflowSteps(["a", "b", "c"], "c", "Done").map((s) => s.mark),
    ["done", "done", "done"],
  );
  assert.deepEqual(
    workflowSteps(["a", "b", "c"], "chat", "Running").map((s) => s.mark),
    ["upcoming", "upcoming", "upcoming"],
  );
  assert.deepEqual(
    workflowSteps(["a", "b", "c"], "b", "Running").map((s) => s.mark),
    ["done", "active", "upcoming"],
  );
});
