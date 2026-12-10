// Acceptance test for the read-only dashboard (ADR-0105, re-skinned with Mantine in ADR-0108 §5).
// Registry: acceptance/criteria.yaml (ADR-0100).
import assert from "node:assert/strict";
import test from "node:test";
import { createElement as h } from "react";

import { ItemDetail } from "../../src/components/ItemDetail.tsx";
import { ItemsList } from "../../src/components/ItemsList.tsx";
import { Transcript } from "../../src/components/Transcript.tsx";
import type { ItemDetail as ItemDetailData, ItemSummary, Transcript as TranscriptData } from "../../src/lib/api.ts";
import { renderInProvider } from "./support.ts";

const item: ItemSummary = {
  name: "item-1",
  namespace: "default",
  title: "Fix the flaky test",
  phase: "Running",
  stage: "verify",
  round: 1,
  message: "waiting for the check",
  lastCheck: { name: "unit-tests", result: "pass", evidenceRef: "item-1-verify-r1" },
};

const detail: ItemDetailData = {
  item,
  workflow: {
    name: "factory",
    stages: ["classify", "verify"],
    phases: [
      { name: "inception", stages: ["classify"] },
      { name: "verification", stages: ["verify"] },
    ],
  },
  runs: [{ name: "item-1-implement-r1", phase: "Succeeded", stage: "implement", step: "edit", result: { outcome: "pass" } }],
  checks: [
    { name: "item-1-verify-r1", phase: "Succeeded", check: "unit-tests", commit: "c0ffee1234", result: "pass" },
  ],
  workspaces: [{ name: "item-1-repo-a", phase: "Ready", repository: "repo-a", baseCommit: "aaaa1111" }],
  approvals: [],
  clarifications: [],
  outbox: [],
};

const transcript: TranscriptData = {
  run: "item-1-implement-r1",
  observed: [{ seq: 1, role: "model", content: "an observed model call" }],
  reported: [{ seq: 1, role: "assistant", content: "a reported runtime event" }],
};

// AC-M6-3: the dashboard renders the items list, the item detail (phase, stage, evidence) and the transcript viewer
// from the API data.
test("AC-M6-3: the dashboard renders the items list, the item detail and the transcript", () => {
  // The items list.
  const listHtml = renderInProvider(h(ItemsList, { items: [item] }));
  assert.match(listHtml, /Fix the flaky test/);
  assert.match(listHtml, /Running/);
  assert.match(listHtml, /unit-tests: pass/);

  // The item detail: phase, stage and the evidence result.
  const detailHtml = renderInProvider(h(ItemDetail, { detail }));
  assert.match(detailHtml, /Running/); // phase
  assert.match(detailHtml, /verify/); // stage
  assert.match(detailHtml, /unit-tests: pass/); // evidence result
  assert.match(detailHtml, /item-1-implement-r1/); // a child run the UI can view a transcript for

  // The transcript viewer: observed and reported, visually distinct.
  const transcriptHtml = renderInProvider(h(Transcript, { transcript }));
  assert.match(transcriptHtml, /class="observed"/);
  assert.match(transcriptHtml, /class="reported"/);
  assert.match(transcriptHtml, /an observed model call/);
  assert.match(transcriptHtml, /a reported runtime event/);
});
