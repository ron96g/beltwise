// Unit-level acceptance tests for M33 — ask an agent (explain), ADR-0144.

import assert from "node:assert/strict";
import { test } from "node:test";

import type { ItemDetail } from "../../src/lib/api";
import { explainTools } from "../../src/lib/explain/explainer";
import { EXPLAIN_CONTRACT, EXPLAIN_TOOL_NAMES, explainContext, explainSystem, resolveRun, trimTranscript } from "../../src/lib/explain/prompt";
import { isPrimaryShortcut, primaryShortcutLabel } from "../../src/lib/primary-shortcut";
import { chatTools } from "../../src/app/api/chat/route";

const detail = {
  item: { name: "it", title: "An item" },
  runs: [
    { name: "it-design-r1", stage: "design", step: "design", phase: "Succeeded", agentRef: { name: "architect" }, inputs: ["signal"], superseded: true },
    { name: "it-design-r2", stage: "design", step: "design", phase: "Succeeded", agentRef: { name: "architect" }, inputs: ["signal"], result: { outcome: "pass", summary: "designed" } },
  ],
  artifacts: [{ name: "it-adr", stage: "design", type: "adr", format: "markdown", content: "# ADR", producedBy: { name: "it-design-r2" } }],
  checks: [], workspaces: [], approvals: [], clarifications: [], outbox: [],
} as unknown as ItemDetail;

// AC-M33-5: the explain prompt is the producing agent's persona plus the fixed explain contract; the context carries
// the quote, the run's inputs by name, its artifacts and the trimmed observed record; the thread is carried.
test("AC-M33-5: the explain prompt and context are assembled from the agent and its run", () => {
  const sys = explainSystem("You are the architect.", "architect");
  assert.ok(sys.startsWith("You are the architect.") && sys.includes(EXPLAIN_CONTRACT));
  assert.match(explainSystem(undefined, "x"), /factory agent "x"/);
  const ctx = explainContext({ detail, run: detail.runs[1]!, observed: [{ seq: 1, role: "model", content: "I chose the cache because watches are cheap" }],
    question: "Why the cache?", quote: "uses a cache", thread: [{ question: "Q0", answer: "A0" }] });
  for (const want of ["> uses a cache", "Inputs (read with get_run_input): signal", "it-adr (adr)", "[1] model: I chose the cache", "Q: Q0", "## The question\nWhy the cache?"])
    assert.ok(ctx.includes(want), want);
});

// AC-M33-6: the observed record is trimmed to a budget — entries relevant to the quote/question first, then the
// newest — and kept in order; each entry is clipped.
test("AC-M33-6: the transcript is trimmed to the budget, relevant and newest first", () => {
  const entries = Array.from({ length: 50 }, (_, i) => ({ seq: i, role: "model", content: `entry ${i} ${"x".repeat(300)}` }));
  entries[3]!.content = "the namespace cache decision";
  const t = trimTranscript(entries, "why the namespace cache?", 2000);
  assert.ok(t.entries.some((e) => e.seq === 3), "the relevant old entry is kept");
  assert.ok(t.entries.some((e) => e.seq === 49), "the newest is kept");
  assert.ok(!t.entries.some((e) => e.seq === 10), "an old irrelevant one is dropped");
  assert.deepEqual(t.entries.map((e) => e.seq), [...t.entries.map((e) => e.seq)].sort((a, b) => a - b));
  assert.equal(t.dropped, 50 - t.entries.length);
  assert.ok(trimTranscript([{ seq: 1, role: "m", content: "y".repeat(10_000) }], "").entries[0]!.content.length <= 2001);
});

// AC-M33-7 (and AC-M8-4, the chat's ask_agent, now an explanation): an explanation has read-only tools only — no publish, no write route; Rivet's ask_agent is an explain.
test("AC-M33-7 / AC-M8-4: the explain tool set is read-only and ask_agent is an explanation", () => {
  assert.deepEqual(Object.keys(explainTools("http://x", detail, "it-design-r2")).sort(), [...EXPLAIN_TOOL_NAMES].sort());
  const rivet = Object.keys(chatTools({ item: "it" }, { explain: async () => { throw new Error("unused"); } }));
  assert.ok(rivet.includes("ask_agent"));
  for (const name of rivet) assert.ok(!/publish|restart|decide|answer_|submit|create|sync/.test(name), name);
});

// AC-M33-8: the target resolves to a run: the named run, the newest live run of a stage/step, or an artifact's producer.
test("AC-M33-8: the explain target resolves to a run", () => {
  assert.equal(resolveRun(detail, { stage: "design" })?.name, "it-design-r2");
  assert.equal(resolveRun(detail, { artifact: "it-adr" })?.name, "it-design-r2");
  assert.equal(resolveRun(detail, { run: "it-design-r1" })?.name, "it-design-r1");
  assert.equal(resolveRun(detail, { stage: "nope" }), undefined);
});

// AC-M33-11: Ctrl+Enter / Cmd+Enter is the primary shortcut (not with Alt/Shift), labelled per platform.
test("AC-M33-11: the primary shortcut is Ctrl/Cmd+Enter", () => {
  const k = (o: Partial<KeyboardEvent>) => ({ key: "Enter", ctrlKey: false, metaKey: false, altKey: false, shiftKey: false, ...o });
  assert.ok(isPrimaryShortcut(k({ ctrlKey: true })) && isPrimaryShortcut(k({ metaKey: true })));
  assert.ok(!isPrimaryShortcut(k({})) && !isPrimaryShortcut(k({ ctrlKey: true, shiftKey: true })));
  assert.equal(primaryShortcutLabel("MacIntel"), "⌘+Enter");
  assert.equal(primaryShortcutLabel("Linux x86_64"), "Ctrl+Enter");
});

// AC-M33-12: with no observed record (not retained across a restart) the context says so and carries the run's own
// artifacts instead, bounded, so the agent answers from them and tells the human the record is unavailable.
test("AC-M33-12: an empty transcript degrades to the artifacts", () => {
  const ctx = explainContext({ detail, run: detail.runs[1]!, observed: [], question: "Why?" });
  assert.match(ctx, /observed record is unavailable/);
  assert.match(ctx, /### it-adr \(adr\)\n# ADR/);
  assert.ok(!ctx.includes("older/less relevant entries omitted"));
});
