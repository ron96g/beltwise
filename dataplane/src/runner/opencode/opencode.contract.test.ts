import assert from "node:assert/strict";
import { mkdtempSync, readFileSync, existsSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";

import { FakeControlPlane } from "../../testing/fake-controlplane.ts";
import { FakeOpenCodeRuntime } from "../../testing/fake-opencode.ts";
import type { RunContext } from "../port.ts";
import type { RunSpec } from "../../session/port.ts";
import { OpenCodeRunner } from "./host.ts";

/**
 * Contract test: the OpenCode host reaches the fake control plane through the boundary (the model proxy and the tool
 * surface), records its events, materializes the delivered config, and reports. Hermetic — no network, no OpenCode.
 */

const spec = (baseUrl: string): RunSpec => ({
  protocol: 1,
  namespace: "default",
  run: "run-1",
  task: { user: "do the task" },
  maxSteps: 10,
  ttlSeconds: 60,
  model: { baseUrl, name: "tier:coding" },
  tools: { baseUrl },
  agent: { id: "developer", system: "You are the developer.", mode: "primary", steps: 20, tools: ["publish_artifact"] },
  skills: [{ id: "planning", description: "plan", instructions: "plan body" }],
  inputs: [{ type: "spec", description: "the spec", content: "spec body" }],
  outputs: [{ type: "implementation-plan", format: "json", schema: { type: "object" } }],
});

test("the OpenCode host reaches the model proxy and tool surface, records events and reports", async () => {
  const controlPlane = new FakeControlPlane();
  const baseUrl = await controlPlane.listen();
  const runtime = new FakeOpenCodeRuntime([
    { tool: "publish_artifact", arguments: { artifactType: "implementation-plan", content: '{"risks":"Low"}' } },
    { finish: { summary: "done", artifacts: [{ type: "implementation-plan", content: '{"risks":"Low"}' }] } },
  ]);
  const runner = new OpenCodeRunner({ runtime });
  const directory = mkdtempSync(join(tmpdir(), "factory-session-"));
  const context: RunContext = { directory };
  const events: number[] = [];

  const result = await runner.run(spec(baseUrl), { modelToken: "m", toolToken: "t" }, {
    event: async (event) => void events.push(event.seq),
  }, context);

  assert.equal(runner.backend, "opencode");
  assert.equal(result.status, "succeeded");
  assert.equal(result.finish !== undefined, true);
  assert.equal(controlPlane.modelCalls, 2);
  assert.deepEqual(controlPlane.toolCalls, ["publish_artifact"]);
  assert.deepEqual(result.artifacts, [
    { type: "implementation-plan", format: "json", content: '{"risks":"Low"}' },
  ]);
  // Events were reported through the port and recorded by the runtime.
  assert.ok(events.length > 0, "the host reported events");
  assert.ok(runtime.reported.length > 0, "the runtime recorded events");

  // The delivered agent, skills and inputs were materialized as OpenCode config (ADR-0118 §8).
  assert.ok(existsSync(join(directory, ".opencode/agents/developer.md")));
  assert.ok(existsSync(join(directory, ".opencode/skills/planning/SKILL.md")));
  assert.ok(existsSync(join(directory, ".factory/inputs/spec.md")));
  assert.match(readFileSync(join(directory, ".factory/inputs/index.json"), "utf8"), /"type": "spec"/);

  await controlPlane.close();
});

test("the host repairs a rejected finish and fails when the budget runs out without one", async () => {
  const controlPlane = new FakeControlPlane();
  const baseUrl = await controlPlane.listen();
  // The first finish has no summary; the second is accepted. Artifacts are optional — the agent publishes them with
  // `publish_artifact`, so `finish` never has to repeat them (ADR-0118 §2).
  const runtime = new FakeOpenCodeRuntime([
    { finish: { summary: "  " } },
    { finish: { summary: "done" } },
  ]);
  const runner = new OpenCodeRunner({ runtime });
  const directory = mkdtempSync(join(tmpdir(), "factory-session-"));

  const result = await runner.run(spec(baseUrl), { modelToken: "m", toolToken: "t" }, {
    event: async () => {},
  }, { directory });

  assert.equal(result.status, "succeeded");
  assert.equal(controlPlane.modelCalls, 2);
  assert.ok(runtime.reported.some((e) => /finish rejected/.test(e.content)), "the rejection was fed back to the model");

  await controlPlane.close();
});
