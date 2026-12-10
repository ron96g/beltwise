import assert from "node:assert/strict";
import { spawn, type ChildProcess } from "node:child_process";
import { mkdirSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import test from "node:test";

/**
 * Acceptance test for the sandbox entrypoint (`dataplane/runner.ts`), which runs the **real OpenCode host** against the
 * factory's model proxy and MCP tool surface over a control socket — exactly as it runs inside the bwrap sandbox
 * (ADR-0118 §8, ADR-0119 §6). The control plane is a fake on a Unix socket here; the bwrap proof is the Go acceptance
 * test. It exercises the public surface: the delivered run job files, the socket, and the run's result/events.
 */

const HERE = dirname(fileURLToPath(import.meta.url));
const RUNNER = join(HERE, "..", "..", "runner.ts");
const FIXTURE = join(HERE, "..", "fixtures", "control-unix-server.mjs");

const AGENT_BODY = "AGENT-BODY: You are the planner.";
const SKILL_BODY = "SECRET-SKILL-BODY";
const INPUT_CONTENT = "SECRET-INPUT-CONTENT";

/** Start the fake control plane (model proxy + MCP surface) on a Unix socket; resolve once it is listening. */
function startControl(dir: string): Promise<ChildProcess> {
  const socket = join(dir, "control.sock");
  return new Promise((resolve, reject) => {
    const child = spawn(process.execPath, [FIXTURE, socket], {
      env: { ...process.env, MODEL_REQUESTS_FILE: join(dir, "model.jsonl"), MCP_CALLS_FILE: join(dir, "calls.jsonl") },
      stdio: ["ignore", "ignore", "inherit", "ipc"],
    });
    child.on("message", (message) => {
      if (message === "ready") resolve(child);
    });
    child.on("error", reject);
  });
}

function runEntrypoint(session: string, socket: string): Promise<{ code: number | null; stderr: string }> {
  return new Promise((resolve) => {
    const child = spawn(process.execPath, [RUNNER], {
      env: {
        ...process.env,
        FACTORY_SESSION: session,
        FACTORY_SOCKET: socket,
        FACTORY_TOKEN: "run-token",
        FACTORY_MODEL: "tier:planning",
        FACTORY_TASK: "produce the implementation plan",
        FACTORY_MAX_STEPS: "10",
        FACTORY_NAMESPACE: "default",
        FACTORY_RUN: "run-1",
      },
      stdio: ["ignore", "ignore", "pipe"],
    });
    let stderr = "";
    child.stderr!.on("data", (chunk: Buffer) => (stderr += chunk.toString()));
    child.on("close", (code) => resolve({ code, stderr }));
  });
}

test("AC-M16-6: the sandbox entrypoint runs the real OpenCode host end to end", async () => {
  const dir = mkdtempSync(join(tmpdir(), "factory-entrypoint-"));
  const session = join(dir, "session");
  const control = await startControl(dir);
  const socket = join(dir, "control.sock");
  mkdirSync(session, { recursive: true });
  try {
    writeFileSync(join(session, "AGENTS.md"), "PROJECT-GUIDANCE", "utf8");
    writeFileSync(join(session, "agent.json"), JSON.stringify({ id: "planner", system: AGENT_BODY, mode: "primary", steps: 10, tools: ["publish_artifact"] }), "utf8");
    writeFileSync(join(session, "skills.json"), JSON.stringify([{ id: "planning", description: "synthesize a plan", instructions: SKILL_BODY }]), "utf8");
    writeFileSync(join(session, "inputs.json"), JSON.stringify([{ type: "spec", description: "the spec", content: INPUT_CONTENT }]), "utf8");
    writeFileSync(join(session, "outputs.json"), JSON.stringify([{ type: "implementation-plan", format: "json", schema: { type: "object", required: ["summary"] } }]), "utf8");

    const { code, stderr } = await runEntrypoint(session, socket);
    assert.equal(code, 0, `entrypoint exited ${code}: ${stderr}`);

    // The run succeeded and reported the declared artifact.
    const result = JSON.parse(readFileSync(join(session, "result.json"), "utf8")) as {
      status: string;
      artifacts?: { type: string; format: string; content: string }[];
    };
    assert.equal(result.status, "succeeded");
    assert.deepEqual(result.artifacts, [{ type: "implementation-plan", format: "json", content: '{"summary":"plan"}' }]);

    // The agent's body is the system prompt; the prompt is bounded (no skill body, no input content) — AC-M16-5.
    const requests = readFileSync(join(dir, "model.jsonl"), "utf8").trim().split("\n").map((line) => JSON.parse(line) as { messages: { role: string; content: unknown }[] });
    assert.ok(requests.length >= 1, "the run reached the model proxy");
    const prompt = requests[0]!.messages.map((m) => (typeof m.content === "string" ? m.content : JSON.stringify(m.content))).join("\n");
    assert.match(prompt, /AGENT-BODY: You are the planner/);
    assert.match(prompt, /PROJECT-GUIDANCE/);
    assert.doesNotMatch(prompt, /SECRET-SKILL-BODY/);
    assert.doesNotMatch(prompt, /SECRET-INPUT-CONTENT/);

    // The transcript is reported as JSONL (rule 14); parse it so the escaped tool arguments are readable.
    const events = readFileSync(join(session, "events.jsonl"), "utf8")
      .trim()
      .split("\n")
      .map((line) => JSON.parse(line) as { seq: number; role: string; content: string });

    // A skill's body loads just in time via the skill tool — AC-M16-3.
    assert.ok(
      events.some((e) => e.role === "tool-call" && /"tool":"skill"/.test(e.content)),
      "the skill tool call was recorded",
    );

    // The run published the artifact over the factory's MCP tool surface — AC-M16-6.
    assert.ok(
      events.some((e) => e.role === "tool-call" && /factory_publish_artifact/.test(e.content)),
      "the MCP publish_artifact call was recorded",
    );
    const calls = readFileSync(join(dir, "calls.jsonl"), "utf8");
    assert.match(calls, /"name":"publish_artifact"/);

    // The transcript's sequence is monotonic (rule 14).
    assert.deepEqual(events.map((e) => e.seq), events.map((_, i) => i + 1));
  } finally {
    control.kill();
  }
});
