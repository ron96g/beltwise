// Acceptance test: a read-only run (a fan-out branch, ADR-0170 §2) gets no editing or shell tool.
// Registry: acceptance/criteria.yaml (AC-P1-2).
import assert from "node:assert/strict";
import { mkdtempSync, readFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";

import { materialize } from "../../src/runner/opencode/materialize.ts";
import type { RunSpec } from "../../src/session/port.ts";

function spec(readOnly: boolean): RunSpec {
  return {
    protocol: 1,
    namespace: "default",
    run: "item-1-review-specialist-review-security-r1",
    task: { user: "review" },
    maxSteps: 10,
    ttlSeconds: 60,
    model: { baseUrl: "http://proxy" },
    tools: { baseUrl: "http://tools" },
    agent: { id: "security-reviewer", system: "sys", tools: ["read", "grep", "edit", "write", "shell", "bash"] },
    subagents: [{ id: "helper", system: "sub", mode: "subagent", tools: ["read", "edit"] }],
    readOnly,
  } as RunSpec;
}

const allows = (md: string, tool: string) => new RegExp(`action: "${tool}"\\n\\s+resource: "\\*"\\n\\s+effect: "allow"`).test(md);

test("AC-P1-2: a read-only run's agent and subagents get no editing or shell tools", () => {
  const ro = mkdtempSync(join(tmpdir(), "p1-ro-"));
  const m = materialize(ro, spec(true));
  const agent = readFileSync(join(ro, m.agent.path), "utf8");
  const sub = readFileSync(join(ro, m.subagents[0].path), "utf8");
  for (const tool of ["edit", "write", "shell", "bash"]) {
    assert.equal(allows(agent, tool), false, `agent still allows ${tool}`);
  }
  assert.equal(allows(sub, "edit"), false);
  assert.equal(allows(agent, "read"), true);

  const rw = mkdtempSync(join(tmpdir(), "p1-rw-"));
  const w = materialize(rw, spec(false));
  assert.equal(allows(readFileSync(join(rw, w.agent.path), "utf8"), "edit"), true);
  // `bash` is OpenCode's alias for its `shell` tool, so a write run allows the `shell` action either way.
  assert.equal(allows(readFileSync(join(rw, w.agent.path), "utf8"), "shell"), true);
});
