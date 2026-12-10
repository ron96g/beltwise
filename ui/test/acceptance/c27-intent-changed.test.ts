// Acceptance test for the derived "intent changed" marker (ADR-0175 §3).
// Registry: acceptance/criteria.yaml (AC-C27-5).
import assert from "node:assert/strict";
import test from "node:test";
import { createElement as h } from "react";

import { StageCards } from "../../src/components/StageCards.tsx";
import type { ItemDetail } from "../../src/lib/api.ts";
import { renderInProvider } from "./support.ts";

function detail(intentChanged: boolean): ItemDetail {
  return {
    item: { name: "item-1", namespace: "default", title: "Review", phase: "Done", stage: "review", round: 1, message: "" },
    workflow: { name: "pr-review", stages: ["review"], phases: [{ name: "review", stages: ["review"] }] },
    stages: [{ name: "review", phase: "review", state: "done", steps: [], intentChanged }],
    runs: [],
    checks: [],
    workspaces: [],
    approvals: [],
    clarifications: [],
    outbox: [],
  };
}

const render = (d: ItemDetail) =>
  renderInProvider(
    h(StageCards, {
      detail: d,
      phase: { name: "review", stages: ["review"], status: "done" },
      onOpenStage: () => {},
      onOpenRun: () => {},
    }),
  );

test("AC-C27-5: a stage whose runs read an older signal is marked 'intent changed since this ran'", () => {
  const marked = render(detail(true));
  assert.match(marked, /data-intent-changed="review"/);
  assert.match(marked, /intent changed since this ran/);
  assert.doesNotMatch(render(detail(false)), /intent changed since this ran/);
});
