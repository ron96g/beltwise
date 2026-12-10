import assert from "node:assert/strict";
import test from "node:test";

import { asRetrospectiveReport, effectSentence, evidenceCount, evidenceRef, fewData, formatValue, gapText, groupEvidence, headerCounts, sampleCaption, scaleMax, targetLabel, verdictSentence, type MetricDisplay } from "./retrospective.ts";

test("AC-RT1-10: evidence names shorten to item number, step word and round, grouped by item", () => {
  const r = evidenceRef("controlplane-pull-requests-887-analyze-specialist-review-design-r4");
  assert.deepEqual(r, { name: r.name, item: "controlplane-pull-requests-887", label: "887 · design · r4", isRun: true });
  assert.equal(evidenceRef("old-1-spec-review-r1").label, "1 · review · r1");
  assert.equal(evidenceRef("some-approval").isRun, false);
  const groups = groupEvidence(["a-pr-887-x-design-r4", "a-pr-665-x-security-r2", "a-pr-887-x-correctness-r2"]);
  assert.deepEqual(groups.map((g) => [g.item, g.refs.length]), [["a-pr-887", 2], ["a-pr-665", 1]]);
  assert.equal(evidenceCount(["a-1-x-r1", "a-2-y-r2"]), "2 runs");
  assert.equal(evidenceCount(["a-1-x-r1", "approval"]), "2 references");
});

const PERCENT: MetricDisplay = { label: "Refused publishes", unit: "percent", direction: "lower", sampleNoun: "publishes" };
const PER_RUN: MetricDisplay = { label: "Refused publishes", unit: "perRun", unitNoun: "refusals", direction: "lower", sampleNoun: "runs" };

test("AC-RT1-9: the effect reads in plain language with the metric's registered display", () => {
  const e = { metric: "publish-refusals", display: PERCENT, scope: { kind: "artifactType", name: "branch-findings" }, target: 0.1, minSamples: 12, baseline: { value: 0.385, samples: 26 } };
  assert.equal(effectSentence(e), "Refused publishes (branch-findings) · now 38.5 % → goal ≤ 10 % · lower is better");
  assert.equal(sampleCaption(e), "measured over 26 publishes; re-checked at the next retrospective once ≥ 12 new publishes used the changed definition");
  assert.equal(gapText(0.385, 0.1), "−74 % to goal");
  assert.equal(fewData(e), "");
  assert.equal(fewData({ ...e, baseline: { value: 0.4, samples: 4 } }), "few data (n=4)");
  assert.equal(formatValue(2.75, PER_RUN), "2.75 refusals per run");
  assert.equal(formatValue(90, { ...PER_RUN, unit: "seconds" }), "90 s");
  assert.equal(scaleMax([0.385, 0.1], PERCENT), 0.385 * 1.15);
  assert.equal(effectSentence({ ...e, baseline: undefined }), "Refused publishes (branch-findings) · no measurement yet → goal ≤ 10 % · lower is better");
  assert.equal(verdictSentence({ actionItem: "ai-1", metric: "x", display: PERCENT, scope: e.scope, baseline: { value: 0.385, samples: 26 },
    current: { value: 0.12, samples: 14 }, verdict: "improved" }), "improved: 38.5 % → 12 %");
  assert.equal(targetLabel({ kind: "Skill", name: "specialist-review" }), "Skill · specialist-review");
});

test("AC-RT1-8: a report is read, counted, and anything else is not a report", () => {
  const r = asRetrospectiveReport({ window: "1 day", summary: "S", wentWell: ["ok"], issues: [{ title: "I", evidence: ["a-1-x-r1"] }],
    decisions: [{ id: "ai-1", evidence: ["a-1-x-r1", "a-2-y-r1"] }] });
  assert.ok(r);
  assert.equal(headerCounts(r), "1 action item · 1 issue · 2 cited");
  assert.equal(asRetrospectiveReport({ verdict: "x" }), null);
});
