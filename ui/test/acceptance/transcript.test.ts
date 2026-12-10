// Acceptance test for the transcript viewer (ADR-0106 §1, re-skinned with Mantine in ADR-0108 §5, ADR-0080 §8, ADR-0100).
// Registry: acceptance/criteria.yaml (AC-M7-3).
import assert from "node:assert/strict";
import test from "node:test";
import { createElement as h } from "react";

import { Transcript } from "../../src/components/Transcript.tsx";
import type { RunSummary, Transcript as TranscriptData } from "../../src/lib/api.ts";
import { renderInProvider } from "./support.ts";

const transcript: TranscriptData = {
  run: "item-1-implement-r1",
  observed: [
    { seq: 1, role: "model", content: "an observed model call" },
    { seq: 2, role: "tool:read_file", content: "read a.go" },
  ],
  reported: [{ seq: 1, role: "assistant", content: "a reported runtime event" }],
};

const runs: RunSummary[] = [
  { name: "item-1-implement-r1", phase: "Succeeded", stage: "implement", step: "edit" },
  { name: "item-1-verify-r1", phase: "Running", stage: "verify", step: "check" },
];

// AC-M7-3: the transcript viewer keeps the factory-observed record and the runtime-reported events separate with role
// labels, and renders the transcript of the selected run.
test("AC-M7-3: the transcript viewer keeps observed and reported separate with role labels and shows the selected run", () => {
  const html = renderInProvider(
    h(Transcript, { transcript, runs, selectedRun: "item-1-implement-r1", itemName: "item-1" }),
  );

  // The two records stay separate (the semantic markers) and are labelled.
  assert.match(html, /class="observed"/);
  assert.match(html, /class="reported"/);
  assert.match(html, /Observed \(factory\)/);
  assert.match(html, /Reported \(runtime\)/);

  // Role labels and verbatim (pre-wrapped) content.
  assert.match(html, /model/);
  assert.match(html, /tool:read_file/);
  assert.match(html, /assistant/);
  assert.match(html, /an observed model call/);
  assert.match(html, /a reported runtime event/);
  assert.match(html, /sf-pre/);

  // The selected run's transcript, and a selector link to each run.
  assert.match(html, /Transcript · item-1-implement-r1/);
  assert.match(html, /href="\/items\/item-1\?run=item-1-implement-r1"/);
  assert.match(html, /href="\/items\/item-1\?run=item-1-verify-r1"/);

  // Empty states.
  const emptyHtml = renderInProvider(h(Transcript, { transcript: { run: "run-1", observed: [], reported: [] } }));
  assert.match(emptyHtml, /No observed entries\./);
  assert.match(emptyHtml, /No reported events\./);
});
