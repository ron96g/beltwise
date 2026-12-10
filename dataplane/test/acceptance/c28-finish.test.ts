import assert from "node:assert/strict";
import { mkdtempSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";

import { OpenCodeRunner } from "../../src/runner/opencode/host.ts";
import { httpOutputLedger, type OutputLedger } from "../../src/runner/opencode/outputs.ts";
import type { RunResult, RunSpec } from "../../src/session/port.ts";
import { FakeControlPlane } from "../../src/testing/fake-controlplane.ts";
import { FakeOpenCodeRuntime, type FakeStep } from "../../src/testing/fake-opencode.ts";

/**
 * C28 (ADR-0176): a run never finishes over an unrecorded output. The host is driven through the Runner port with a
 * fake OpenCode that runs a step's tool calls concurrently, and a fake factory that records publishes and answers the
 * output ledger (`GET /run/outputs`).
 */

function spec(baseUrl: string): RunSpec {
  return {
    protocol: 1,
    namespace: "default",
    run: "item-implement-u2-r23",
    task: { user: "implement unit U2" },
    maxSteps: 10,
    ttlSeconds: 60,
    model: { baseUrl, name: "tier:coding" },
    tools: { baseUrl },
    agent: { id: "implementer", system: "You implement.", mode: "primary", steps: 40, tools: ["read", "publish_artifact"] },
    skills: [{ id: "impl", description: "implement", instructions: "do it" }],
    inputs: [],
    repositories: ["demo"],
    outputs: [
      { type: "source-code", format: "markdown" },
      { type: "unit-result", format: "json", schema: { type: "object" } },
    ],
    unit: "U2",
  };
}

const publish = (type: string, content = "{}"): { tool: string; arguments: Record<string, unknown> } => ({
  tool: "publish_artifact",
  arguments: { artifactType: type, content },
});
const finish = { finish: { summary: "unit U2 implemented" } };

async function run(
  script: FakeStep[],
  setup: (cp: FakeControlPlane) => void,
  ledger?: (baseUrl: string) => OutputLedger,
): Promise<{ result: RunResult; cp: FakeControlPlane; runtime: FakeOpenCodeRuntime; events: { role: string; content: string }[] }> {
  const cp = new FakeControlPlane();
  cp.declaredOutputs = ["source-code", "unit-result"];
  setup(cp);
  const baseUrl = await cp.listen();
  const runtime = new FakeOpenCodeRuntime(script);
  const runner = new OpenCodeRunner({ runtime, outputs: (ledger ?? ((u) => httpOutputLedger({ baseUrl: u }, "t")))(baseUrl) });
  const events: { role: string; content: string }[] = [];
  const result = await runner.run(spec(baseUrl), { modelToken: "m", toolToken: "t" }, { event: async (e) => void events.push(e) }, {
    directory: mkdtempSync(join(tmpdir(), "factory-c28-")),
  });
  await cp.close();
  return { result, cp, runtime, events };
}

test("AC-C28-1: a finish in the same step as a publish is corrected, never accepted over an unrecorded output, and never blocked", async () => {
  // The incident: publish(source-code), publish(unit-result) and finish in ONE step; the publishes are slow. finish is
  // evaluated at once (not held for the other calls); the still-unrecorded unit-result comes back as finish's
  // correction, and the next finish — after the publishes landed — is accepted. Nothing is lost and nothing stalls.
  const { result, cp, events } = await run(
    [{ parallel: [publish("source-code", "# code"), publish("unit-result"), finish] }, finish],
    (cp) => {
      cp.publishDelayMs = 150;
    },
  );
  assert.equal(result.status, "succeeded", result.message);
  assert.deepEqual([...cp.recorded].sort(), ["source-code", "unit-result"]);
  assert.ok(
    events.some((e) => /"unit-result" is declared but not recorded/.test(e.content)),
    "the unrecorded output must be returned as a correction",
  );
  // The ledger was consulted before the publishes were recorded — finish is not held for them.
  assert.ok(cp.log.indexOf("outputs") < cp.log.indexOf("publish:unit-result"), cp.log.join(","));
});

test("AC-C28-2: a declared output the factory did not record is finish's correction, and the run continues", async () => {
  const { result, cp, events } = await run(
    [
      { parallel: [publish("source-code", "# code"), publish("unit-result")] },
      finish,
      publish("unit-result"),
      finish,
    ],
    (cp) => cp.refuse.add("unit-result"),
  );
  // The first finish is rejected naming only the unrecorded output (source-code was recorded, unit-result refused);
  // the agent publishes it again and the second finish is still refused, so the run never succeeds silently.
  const rejection = events.find((e) => e.content.startsWith("finish rejected"));
  assert.ok(rejection, "the first finish must be corrected");
  assert.match(rejection!.content, /"unit-result" is declared but not recorded/);
  assert.doesNotMatch(rejection!.content, /"source-code"/);
  assert.notEqual(result.status, "succeeded");
  assert.equal(cp.recorded.has("unit-result"), false);
});

test("AC-C28-2: once the missing output is recorded, finish is accepted", async () => {
  let cpRef: FakeControlPlane | undefined;
  const { result, events } = await run(
    [{ parallel: [publish("source-code", "# code"), finish] }, publish("unit-result"), finish],
    (cp) => {
      cpRef = cp;
    },
  );
  assert.ok(cpRef);
  assert.equal(result.status, "succeeded", result.message);
  assert.ok(events.some((e) => /"unit-result" is declared but not recorded/.test(e.content)));
});

test("AC-C28-2: a factory that cannot answer is a correction, never an accept", async () => {
  const failing: OutputLedger = { status: async () => Promise.reject(new Error("socket closed")) };
  const { result, events } = await run([finish], () => {}, () => failing);
  assert.notEqual(result.status, "succeeded");
  assert.ok(events.some((e) => /could not confirm your published outputs/.test(e.content)));
});
