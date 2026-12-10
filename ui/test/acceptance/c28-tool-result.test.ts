// Acceptance test for the observed tool answer in the run inspector's transcript (ADR-0176 §4).
// Registry: acceptance/criteria.yaml (AC-C28-4).
import assert from "node:assert/strict";
import test from "node:test";
import { createElement as h } from "react";

import { Transcript } from "../../src/components/Transcript.tsx";
import type { Transcript as TranscriptData } from "../../src/lib/api.ts";
import { renderInProvider } from "./support.ts";

const transcript: TranscriptData = {
  run: "item-1-implement-u2-r23",
  observed: [
    { seq: 1, role: "tool:publish_artifact", content: '{"artifactType":"source-code","content":"x"}' },
    { seq: 2, role: "tool-result:publish_artifact", content: '{"accepted":true,"name":"a"}' },
    { seq: 3, role: "tool:publish_artifact", content: '{"artifactType":"unit-result","content":"{}"}' },
    { seq: 4, role: "tool-result:publish_artifact", content: '{"accepted":false,"violations":["unit is required"]}' },
    { seq: 5, role: "tool-result:publish_artifact", content: '{"error":"locate run: not found"}' },
  ],
  reported: [{ seq: 1, role: "tool-result", content: "ok" }],
};

test("AC-C28-4: the run inspector shows each factory tool's answer — accepted, refused or an error", () => {
  const html = renderInProvider(h(Transcript, { transcript }));
  assert.match(html, /tool-result:publish_artifact/);
  assert.match(html, /data-tool-answer="accepted"/);
  assert.match(html, /data-tool-answer="refused"/);
  assert.match(html, /unit is required/);
  assert.match(html, /data-tool-answer="error"/);
  // The runtime's reported "ok" stays a transport fact, never badged as the factory's answer.
  assert.equal((html.match(/data-tool-answer=/g) ?? []).length, 3);
});
