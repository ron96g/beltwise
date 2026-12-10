// Unit-level acceptance tests for M35 — feedback through Rivet (ADR-0148).

import assert from "node:assert/strict";
import { test } from "node:test";

import { chatTools } from "../../src/app/api/chat/route";
import { ACTION_TOOL_NAMES } from "../../src/lib/rivet/actions";
import { anchorNotes, normalize, quoteOccurs } from "../../src/lib/rivet/feedback";

const md = { name: "it-spec", stage: "plan", type: "spec", format: "markdown", content: "## AC4\n\nThe  manager\n  caches every namespace." };
const json = { name: "it-plan", stage: "plan", type: "implementation-plan", format: "json", content: JSON.stringify({ decisions: [{ id: "D2", recommendation: "Use the\nmigration job." }] }) };
const detail = { artifacts: [md, json] };

// AC-M35-1: a quote anchors when it occurs verbatim in the artifact (whitespace normalised) — in Markdown content or in
// a JSON artifact's rendered string values — and never when it is paraphrased or too short.
test("AC-M35-1: quotes anchor verbatim with whitespace normalised", () => {
  assert.equal(normalize("  a \n\t b "), "a b");
  assert.ok(quoteOccurs(md, "The manager caches every namespace."));
  assert.ok(quoteOccurs(json, "Use the migration job."));
  assert.ok(!quoteOccurs(md, "The manager caches all namespaces."));
  assert.ok(!quoteOccurs(md, "Th"));
});

// AC-M35-2: anchoring returns the notes with their artifact type and stage, or a repair error per failing note
// (unknown/superseded artifact with the live list; a non-verbatim quote; an empty comment) — never a partial set.
test("AC-M35-2: anchoring validates every note and returns repair errors", () => {
  const ok = anchorNotes(detail, [{ artifact: "it-plan", quote: "Use the migration  job.", comment: "prefer it" }]);
  assert.deepEqual(ok, { notes: [{ artifact: "it-plan", type: "implementation-plan", stage: "plan", quote: "Use the migration job.", comment: "prefer it" }] });
  const bad = anchorNotes(detail, [
    { artifact: "it-plan", quote: "Use the migration job.", comment: "fine" },
    { artifact: "gone", quote: "x", comment: "y" },
    { artifact: "it-spec", quote: "every namespace is cached", comment: "vague" },
    { artifact: "it-spec", quote: "caches every namespace", comment: " " },
  ]);
  assert.ok("problems" in bad);
  if ("problems" in bad) {
    assert.deepEqual(bad.problems.map((p) => p.note), [2, 3, 4]);
    assert.match(bad.problems[0]!.repair, /it-spec \(spec, plan\)/);
    assert.match(bad.problems[1]!.repair, /get_artifact/);
  }
});

// AC-M35-3: propose_feedback is a server tool (validated before any card); add_feedback is gone; submit_feedback stays
// a human-confirmed action.
test("AC-M35-3: the feedback tools", () => {
  const tools = Object.keys(chatTools({ item: "it" }, { explain: async () => { throw new Error("unused"); } }));
  assert.ok(tools.includes("propose_feedback"));
  assert.ok(!ACTION_TOOL_NAMES.includes("add_feedback") && ACTION_TOOL_NAMES.includes("submit_feedback"));
});
