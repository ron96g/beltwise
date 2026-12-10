import assert from "node:assert/strict";
import { test } from "node:test";

import { duration, nowLines } from "./now.ts";

const NOW = Date.parse("2026-11-30T12:10:00Z");
const item = { name: "it", phase: "Running", message: "running" } as never;

// AC-M36-5 (and AC-C17-5: a scoped check shows its scope): the Now strip names what runs (agent/check, step, unit, elapsed, model calls, last activity) with a Watch
// live target, marks queued work, warns when a running thing has been silent longer than the threshold, and says
// what waits for a human.
test("AC-M36-5: the Now strip derivation", () => {
  assert.equal(duration(372), "6m 12s");
  assert.equal(duration(40), "40s");
  const lines = nowLines({
    item,
    staleAfterSeconds: 300,
    activity: [
      { kind: "run", name: "r1", agent: "developer", step: "write-code", unit: "U1", phase: "Running", startedAt: "2026-11-30T12:03:48Z", modelCalls: 14, lastAt: "2026-11-30T12:09:40Z", last: "tool bash" },
      { kind: "check", name: "c1", check: "controlplane/build", scope: "changed [spectre]", unit: "U1", phase: "Running", startedAt: "2026-11-30T12:00:00Z", lastAt: "2026-11-30T12:03:00Z", last: "output" },
      { kind: "check", name: "c2", check: "controlplane/test", phase: "Pending", startedAt: "2026-11-30T12:09:00Z" },
    ],
  }, NOW);
  assert.equal(lines[0]!.text, "agent developer · step write-code · unit U1 · 6m 12s · 14 model calls · last: tool bash 20s ago");
  assert.deepEqual(lines[0]!.watch, { kind: "run", name: "r1" });
  assert.equal(lines[0]!.stale, false);
  assert.equal(lines[1]!.text, "check controlplane/build · changed [spectre] · unit U1 · 10m 00s · last output 7m 00s ago");
  assert.equal(lines[1]!.stale, true);
  assert.equal(lines[1]!.staleText, "no output for 7m 00s");
  assert.equal(lines[2]!.tone, "queued");
  assert.equal(lines[2]!.stale, false);
  const waiting = nowLines({ item: { ...(item as object), phase: "AwaitingApproval", message: "waiting for a human decision" } as never }, NOW);
  assert.deepEqual(waiting.map((l) => l.text), ["waiting for you: a decision (see Action required)"]);
});
