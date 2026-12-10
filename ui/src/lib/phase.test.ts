// Unit tests for the phase view model (ADR-0112 §1). The criteria are proven in the browser (test/e2e/phase-view.spec.ts);
// these pin the pure derivation quickly.
import assert from "node:assert/strict";
import test from "node:test";

import type { ItemDetail } from "./api";
import { defaultPhase, derivePhaseArtifact, derivePhases } from "./phase";

const detail: ItemDetail = {
  item: {
    name: "item-1",
    namespace: "default",
    title: "Fix the bug",
    phase: "Running",
    stage: "code-review",
    round: 1,
    message: "verifying",
    lastCheck: { name: "unit-tests", result: "pass", evidenceRef: "item-1-verify-r1" },
  },
  workflow: {
    name: "factory",
    stages: ["classify", "triage", "design", "implement", "code-review", "finish"],
    phases: [
      { name: "inception", stages: ["classify", "triage"] },
      { name: "construction", stages: ["design", "implement"] },
      { name: "verification", stages: ["code-review"] },
      { name: "ship", stages: ["finish"] },
    ],
  },
  runs: [
    {
      name: "item-1-classify-r1",
      phase: "Succeeded",
      stage: "classify",
      step: "classify",
      agentRef: { name: "analyst" },
      result: { outcome: "pass", summary: "## Findings" },
    },
    {
      name: "item-1-implement-r1",
      phase: "Succeeded",
      stage: "implement",
      step: "edit",
      agentRef: { name: "developer" },
      result: { outcome: "pass", summary: "## Implementation" },
    },
  ],
  checks: [
    { name: "item-1-verify-r1", phase: "Succeeded", check: "unit-tests", commit: "c0ffee", result: "pass", log: "ok" },
  ],
  workspaces: [],
  approvals: [],
  clarifications: [],
  outbox: [],
};

test("derivePhases marks the phases from the item's current position", () => {
  assert.deepEqual(
    derivePhases(detail).map((p) => `${p.name}:${p.status}`),
    ["inception:done", "construction:done", "verification:active", "ship:upcoming"],
  );
  // A Done item marks every phase done.
  assert.deepEqual(
    derivePhases({ ...detail, item: { ...detail.item, phase: "Done" } }).map((p) => p.status),
    ["done", "done", "done", "done"],
  );
  // A stage outside every phase leaves no phase active.
  assert.deepEqual(
    derivePhases({ ...detail, item: { ...detail.item, stage: "chat" } }).map((p) => p.status),
    ["upcoming", "upcoming", "upcoming", "upcoming"],
  );
});

test("defaultPhase opens on the current phase, else the last", () => {
  assert.equal(defaultPhase(detail), "verification");
  assert.equal(defaultPhase({ ...detail, item: { ...detail.item, phase: "Done" } }), "ship");
  assert.equal(defaultPhase({ ...detail, workflow: undefined }), undefined);
});

test("derivePhaseArtifact picks the phase's one main artifact", () => {
  const phases = derivePhases(detail);
  // A phase with a run: its primary run result, as Markdown.
  const inception = derivePhaseArtifact(detail, phases[0]);
  assert.equal(inception.kind, "run");
  assert.equal(inception.markdown, "## Findings");
  assert.equal(inception.runName, "item-1-classify-r1");

  // The current phase with no run: its check evidence.
  const verification = derivePhaseArtifact(detail, phases[2]);
  assert.equal(verification.kind, "check");
  assert.equal(verification.markdown, "ok");

  // A phase that produced nothing: an explicit empty artifact.
  assert.equal(derivePhaseArtifact(detail, phases[3]).kind, "empty");
});

test("derivePhaseArtifact prefers a phase's typed artifact over a run summary (ADR-0113)", () => {
  const withArtifact: ItemDetail = {
    ...detail,
    artifacts: [
      {
        name: "item-1-classify-r1-implementation-plan",
        stage: "classify",
        type: "implementation-plan",
        format: "json",
        content: '{"risks":"Low"}',
        createdAt: "2026-11-28T10:06:00Z",
      },
      {
        name: "item-1-implement-r1-spec",
        stage: "implement",
        type: "spec",
        format: "markdown",
        content: "# Spec\n\nProse.",
        createdAt: "2026-11-28T10:16:00Z",
      },
    ],
  };
  const phases = derivePhases(withArtifact);

  // A JSON artifact renders as a fenced code block and is labelled by type · format.
  const inception = derivePhaseArtifact(withArtifact, phases[0]);
  assert.equal(inception.kind, "artifact");
  assert.equal(inception.source, "implementation-plan · json");
  assert.match(inception.markdown, /```json/);
  assert.match(inception.markdown, /"risks"/);

  // A markdown artifact renders as prose, not the run summary.
  const construction = derivePhaseArtifact(withArtifact, phases[1]);
  assert.equal(construction.kind, "artifact");
  assert.equal(construction.markdown, "# Spec\n\nProse.");
});
