import assert from "node:assert/strict";
import { mkdtempSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";

import { FakeControlPlane } from "../testing/fake-controlplane.ts";
import type { RunSpec } from "../session/port.ts";
import type { Runner } from "./port.ts";

// The model response the runner saw, captured so the test can assert the boundary's shape (ADR-0110 §1).
let modelContentType: string | null = null;
let modelBody = "";
// The outputs the run job carried, captured so the test can assert the runner receives them (ADR-0113 §5).
let seenOutputs: RunSpec["outputs"];
// The Unit id the run job carried, captured so the test can assert the runner receives it (ADR-0114 §2).
let seenUnit: RunSpec["unit"];

/** A trivial runner used to exercise the fake control plane through the boundary. */
const runner: Runner = {
  backend: "test",
  async run(spec, secrets, report) {
    seenOutputs = spec.outputs;
    seenUnit = spec.unit;
    const modelRes = await fetch(`${spec.model.baseUrl}/v1/chat/completions`, {
      method: "POST",
      headers: { authorization: `Bearer ${secrets.modelToken}` },
      body: JSON.stringify({ model: spec.model.name, messages: [{ role: "user", content: spec.task.user }] }),
    });
    // The proxy streams the provider's response: an SSE content type and a `data:` body (ADR-0110 §1).
    modelContentType = modelRes.headers.get("content-type");
    modelBody = await modelRes.text();
    // The tool surface (interface 3) is served as MCP (ADR-0119): the runner calls it over the MCP endpoint. The
    // run-end report contract (`finish`) is the data plane's local contract, not an MCP tool (ADR-0119 §3), so the only
    // factory tool the runner reaches over MCP is `publish_artifact` — the authority that validates and records it
    // (ADR-0113 §3).
    await fetch(`${spec.tools.baseUrl}/mcp`, {
      method: "POST",
      headers: { authorization: `Bearer ${secrets.toolToken}` },
      body: JSON.stringify({
        jsonrpc: "2.0",
        id: 1,
        method: "tools/call",
        params: { name: "publish_artifact", arguments: { artifactType: "implementation-plan", content: '{"risks":"Low","decisions":[]}' } },
      }),
    });
    await report.event({ seq: 1, role: "assistant", content: "done" });
    // The run reports a typed artifact draft (ADR-0113): the boundary carries it on the result, untrusted.
    return {
      status: "succeeded",
      finish: { summary: "done" },
      artifacts: [{ type: "implementation-plan", format: "json", content: '{"risks":"Low","decisions":[]}' }],
    };
  },
};

test("a runner reaches the control plane through the boundary and reports", async () => {
  const controlPlane = new FakeControlPlane();
  const baseUrl = await controlPlane.listen();
  const events: number[] = [];

  const result = await runner.run(
    {
      protocol: 1,
      namespace: "default",
      run: "run-1",
      task: { user: "u" },
      agent: { id: "developer", system: "s" },
      maxSteps: 10,
      ttlSeconds: 60,
      model: { baseUrl, name: "tier:coding" },
      tools: { baseUrl },
      unit: "u1",
      outputs: [{ type: "implementation-plan", format: "json", schema: { type: "object" } }],
    },
    { modelToken: "m", toolToken: "t" },
    { event: async (event) => void events.push(event.seq) },
    { directory: mkdtempSync(join(tmpdir(), "factory-run-")) },
  );

  assert.equal(result.status, "succeeded");
  assert.equal(controlPlane.modelCalls, 1);
  assert.deepEqual(controlPlane.toolCalls, ["publish_artifact"]);
  assert.deepEqual(events, [1]);

  // The boundary carries the run's reported artifacts on the result, as untrusted drafts the control plane records
  // (ADR-0113 §2).
  assert.deepEqual(result.artifacts, [
    { type: "implementation-plan", format: "json", content: '{"risks":"Low","decisions":[]}' },
  ]);

  // AC-M14-5: the run job carries the required artifact outputs (type + format + schema) so the agent is told the
  // shape (ADR-0113 §5): the runner sees them on its spec.
  assert.deepEqual(seenOutputs, [{ type: "implementation-plan", format: "json", schema: { type: "object" } }]);

  // AC-M15-2: the run job carries the Unit id the run implements (ADR-0114 §2), so the data plane knows which Unit of
  // the plan's manifest it is delivering.
  assert.equal(seenUnit, "u1");

  // The model boundary streams: an SSE content type and a `data:` chunk, mirroring the real proxy (ADR-0110 §1).
  assert.equal(modelContentType, "text/event-stream");
  assert.match(modelBody, /^data: /m);
  assert.match(modelBody, /data: \[DONE\]/);

  await controlPlane.close();
});
