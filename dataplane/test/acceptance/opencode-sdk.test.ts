import assert from "node:assert/strict";
import { mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";

import { OpenCodeRunner } from "../../src/runner/opencode/host.ts";
import { createOpenCodeRuntime } from "../../src/runner/opencode/sdk.ts";
import type { RunContext } from "../../src/runner/port.ts";
import type { RunResult, RunSpec } from "../../src/session/port.ts";
import { FakeModelServer, type FakeToolCall } from "../../src/testing/fake-model-server.ts";

/**
 * Acceptance tests for the **real** `@opencode/sdk` host (M16 slice 2c, ADR-0118). The hermetic double in
 * `opencode-host.test.ts` proves the host's behaviour; these prove the real embedded SDK loads the materialized
 * `.opencode/agents`/`.opencode/skills` and `AGENTS.md` in the session directory, selects the agent, calls the model
 * through the proxy (a scripted OpenAI-SSE fake), loads a skill just in time and keeps the prompt bounded. The model
 * proxy is the only reachable destination; the data plane has no authority (rule 19).
 */

const AGENT_SYSTEM = "AGENT-BODY: You are the planner. Produce a plan.";
const TASK = "TASK: produce the implementation plan.";
const SKILL_INSTRUCTIONS = "SECRET-SKILL-BODY: when planning, enumerate risks and decisions.";
const INPUT_CONTENT = "SECRET-INPUT-CONTENT: the approved specification body.";
const AGENTS_MD = "AGENTS-MD-CONTENT: project guidance for every agent.";

function runSpec(baseUrl: string): RunSpec {
  return {
    protocol: 1,
    namespace: "default",
    run: "run-1",
    task: { user: TASK },
    maxSteps: 10,
    ttlSeconds: 60,
    model: { baseUrl, name: "tier:planning" },
    tools: { baseUrl },
    agent: { id: "planner", system: AGENT_SYSTEM, mode: "primary", steps: 10, tools: ["read", "publish_artifact"] },
    skills: [{ id: "planning", description: "Synthesize an implementation plan", instructions: SKILL_INSTRUCTIONS }],
    inputs: [{ type: "spec", description: "the approved specification", content: INPUT_CONTENT }],
    outputs: [{ type: "implementation-plan", format: "json", schema: { type: "object" } }],
  };
}

/** The scripted loop: load the skill, then finish with the declared artifact. */
const SCRIPT: FakeToolCall[] = [
  { name: "skill", arguments: { id: "planning" } },
  { name: "finish", arguments: { summary: "the plan is ready", artifacts: [{ type: "implementation-plan", content: '{"summary":"plan"}' }] } },
];

/** The messages of one model request, flattened to a single string for assertions. */
function messages(body: string): string {
  const parsed = JSON.parse(body) as { messages: { role: string; content: unknown }[] };
  return parsed.messages.map((m) => (typeof m.content === "string" ? m.content : JSON.stringify(m.content))).join("\n");
}

/** The system message of one model request. */
function systemPrompt(body: string): string {
  const parsed = JSON.parse(body) as { messages: { role: string; content: unknown }[] };
  return parsed.messages
    .filter((m) => m.role === "system")
    .map((m) => (typeof m.content === "string" ? m.content : ""))
    .join("\n");
}

/** Drives the real host (real SDK, fake model proxy) through the public `Runner` port. */
async function run(script: FakeToolCall[], overrides: Partial<RunSpec> = {}): Promise<{
  result: RunResult;
  server: FakeModelServer;
  directory: string;
  events: { seq: number; role: string; content: string }[];
}> {
  const server = new FakeModelServer(script);
  const baseUrl = await server.listen();
  const dataDir = mkdtempSync(join(tmpdir(), "factory-opencode-"));
  const directory = mkdtempSync(join(tmpdir(), "factory-session-"));
  // `AGENTS.md` in the session directory loads natively (ADR-0118 §5).
  writeFileSync(join(directory, "AGENTS.md"), AGENTS_MD, "utf8");

  const runtime = createOpenCodeRuntime({ dataDir });
  const runner = new OpenCodeRunner({ runtime });
  const events: { seq: number; role: string; content: string }[] = [];
  const context: RunContext = { directory };
  try {
    const result = await runner.run(
      { ...runSpec(baseUrl), ...overrides },
      { modelToken: "model-token", toolToken: "tool-token" },
      { event: async (event) => void events.push(event) },
      context,
    );
    return { result, server, directory, events };
  } finally {
    await runtime.close?.();
    await server.close();
  }
}

test("AC-M16-2, AC-M16-5 (real SDK): the run selects the agent, sends its body as the system prompt and a bounded prompt", async () => {
  const { result, server, directory } = await run(SCRIPT);

  // The run reached the model proxy and completed through the finish contract.
  assert.ok(server.requests.length >= 1, "the run reached the model proxy");
  assert.equal(result.status, "succeeded");
  assert.ok(result.artifacts?.some((a) => a.type === "implementation-plan"), "the declared artifact was reported");

  // The agent was materialized as OpenCode config and the run selected it: its body is the system prompt.
  const agent = readFileSync(join(directory, ".opencode/agents/planner.md"), "utf8");
  assert.match(agent, /AGENT-BODY: You are the planner/);
  assert.match(systemPrompt(server.requests[0]!), /AGENT-BODY: You are the planner/);

  // The prompt is bounded: the agent's body, the task and the input index — no skill body, no input content.
  const first = messages(server.requests[0]!);
  assert.match(first, /TASK: produce the implementation plan\./);
  assert.match(first, /\.factory\/inputs\/spec\.md/);
  assert.match(first, /the approved specification/);
  assert.doesNotMatch(first, /SECRET-SKILL-BODY/);
  assert.doesNotMatch(first, /SECRET-INPUT-CONTENT/);

  // `AGENTS.md` loads natively (ADR-0118 §5).
  assert.match(first, /AGENTS-MD-CONTENT/);
});

test("AC-M16-3 (real SDK): a skill's body loads just in time via the skill tool, never inlined", async () => {
  const { server, events } = await run(SCRIPT);

  // Only the description is advertised: the first model request (before the skill tool is called) has no skill body.
  assert.ok(server.requests.length >= 2, "a second model request followed the skill tool call");
  assert.doesNotMatch(messages(server.requests[0]!), /SECRET-SKILL-BODY/);
  assert.match(messages(server.requests[0]!), /Synthesize an implementation plan/);

  // The body appears only after the model calls the skill tool — progressive disclosure (ADR-0118 §3).
  assert.match(messages(server.requests[1]!), /SECRET-SKILL-BODY/);

  // The skill tool call is recorded to the transcript (rule 14).
  assert.ok(
    events.some((e) => e.role === "tool-call" && /"skill"/.test(e.content)),
    "the skill tool call was recorded",
  );
});

// AC-M16-7 (real SDK): the real embedded host launches a subagent. The child runs in a fresh session (its own model
// request carries the subagent's body, not the parent's), returns only its report, and the parent's prompt stays free of
// the child's context (ADR-0118 §6).
test("AC-M16-7 (real SDK): the host launches a subagent whose report returns to the parent", async () => {
  const server = new FakeModelServer(
    [
      { name: "subagent", arguments: { agent: "code-researcher", description: "research the code", prompt: "Find the answer." } },
      { name: "finish", arguments: { summary: "done", artifacts: [{ type: "implementation-plan", content: '{"summary":"plan"}' }] } },
    ],
    { childReply: "SUBAGENT-REPORT: the answer is 42 (file.ts:12)." },
  );
  const baseUrl = await server.listen();
  const dataDir = mkdtempSync(join(tmpdir(), "factory-opencode-"));
  const directory = mkdtempSync(join(tmpdir(), "factory-session-"));
  const runtime = createOpenCodeRuntime({ dataDir });
  const runner = new OpenCodeRunner({ runtime });
  const events: { seq: number; role: string; content: string }[] = [];
  const spec: RunSpec = {
    ...runSpec(baseUrl),
    subagents: [
      { id: "code-researcher", system: "SUBAGENT-BODY: you research the codebase.", mode: "subagent", steps: 10, tools: ["read"] },
    ],
  };

  try {
    const result = await runner.run(
      spec,
      { modelToken: "model-token", toolToken: "tool-token" },
      { event: async (event) => void events.push(event) },
      { directory },
    );
    assert.equal(result.status, "succeeded");

    // The child ran in a fresh session: a model request carried the subagent's body and the child marker, not the parent's.
    const child = server.requests.find((r) => r.includes("You are a subagent spawned by another session"));
    assert.ok(child, "the subagent ran in a child session");
    assert.match(messages(child!), /SUBAGENT-BODY/);
    assert.doesNotMatch(messages(child!), /AGENT-BODY: You are the planner/);

    // Only the child's report returned to the parent; the child's body is not in the parent's prompt.
    const parent = server.requests.filter((r) => !r.includes("You are a subagent spawned by another session"));
    const last = messages(parent[parent.length - 1]!);
    assert.match(last, /SUBAGENT-REPORT: the answer is 42/);
    assert.doesNotMatch(last, /SUBAGENT-BODY/);

    // The delegation is recorded in the parent's transcript (rule 14).
    assert.ok(
      events.some((e) => e.role === "tool-call" && /"subagent"/.test(e.content)),
      "the subagent delegation was recorded",
    );
  } finally {
    await runtime.close?.();
    await server.close();
  }
});

// AC-M16-8 (real SDK): the step budget is enforced by the real host. A run that never calls `finish` is stopped at
// `maxSteps`, gets one final wrap-up turn asking it to finish, and then fails clearly rather than running past its
// budget (ADR-0118 §2).
test("AC-M16-8 (real SDK): the step budget is enforced with a final wrap-up turn", async () => {
  // The model calls `glob` once and then answers with plain text, so the turn ends without `finish` and the host must
  // nudge it — and eventually stop it at the budget.
  const { result, server } = await run([{ name: "glob", arguments: { pattern: "**/*.ts" } }], { maxSteps: 3 });

  assert.equal(result.status, "failed");
  assert.match(result.message ?? "", /budget without calling finish/);

  // The run was asked to wrap up and finish: the final turn's prompt reached the model proxy.
  assert.ok(
    server.requests.some((r) => r.includes("reached your step budget")),
    "the wrap-up prompt was sent to the model",
  );
  // It stopped near its budget — it never ran to an arbitrary stop.
  assert.ok((result.usage?.steps ?? 0) <= 6, `stopped near the budget, took ${result.usage?.steps} step(s)`);
});

/** Drives the real host (real SDK) against an upstream that always fails, so the failure path is exercised. */
async function runWithError(error: { status: number; body: string; headers?: Record<string, string> }): Promise<{
  result: RunResult;
  events: { seq: number; role: string; content: string }[];
}> {
  const server = new FakeModelServer([], { error });
  const baseUrl = await server.listen();
  const dataDir = mkdtempSync(join(tmpdir(), "factory-opencode-"));
  const directory = mkdtempSync(join(tmpdir(), "factory-session-"));
  const runtime = createOpenCodeRuntime({ dataDir });
  const runner = new OpenCodeRunner({ runtime });
  const events: { seq: number; role: string; content: string }[] = [];
  try {
    const result = await runner.run(
      { ...runSpec(baseUrl), maxSteps: 20 },
      { modelToken: "model-token", toolToken: "tool-token" },
      { event: async (event) => void events.push(event) },
      { directory },
    );
    return { result, events };
  } finally {
    await runtime.close?.();
    await server.close();
  }
}

// AC-C29-14 / AC-C5-4 (real SDK): a provider error ends the run with the provider's message and failureClass infrastructure — it never loops to the step budget
// (ADR-0125). A terminal error (402 insufficient credits) fails at once; a transient blip (429) is retried in the pod a
// bounded number of times and then fails (ADR-0201), so it never waits silently either.
test("AC-C5-4 (real SDK): a provider error fails the run, never looping to the budget", async () => {
  // The proxy's shape: HTTP 502, body carries the provider's own 402 and message.
  const terminal = await runWithError({
    status: 502,
    body: JSON.stringify({
      error: {
        type: "upstream_error",
        status: 402,
        message: "model provider https://openrouter.ai/api/v1 returned 402: insufficient credits",
      },
    }),
  });
  assert.equal(terminal.result.status, "failed");
  assert.equal(terminal.result.failureClass, "infrastructure", "a provider failure is an infrastructure stop (ADR-0178)");
  assert.match(terminal.result.message ?? "", /402/);
  assert.match(terminal.result.message ?? "", /insufficient credits/);
  // It failed at once, not after a step-budget loop.
  assert.ok((terminal.result.usage?.steps ?? 0) <= 3, `failed immediately, took ${terminal.result.usage?.steps} step(s)`);
  assert.ok(
    terminal.events.some((e) => e.role === "note" && /model call failed/.test(e.content)),
    "the failure was recorded to the transcript (rule 14)",
  );

  // A transient blip (429) is retried in the pod, bounded; a persistent one fails with the provider's message.
  const transient = await runWithError({
    status: 502,
    body: JSON.stringify({ error: { type: "upstream_error", status: 429, message: "rate limited" } }),
  });
  assert.equal(transient.result.status, "failed");
  assert.equal(transient.result.failureClass, "infrastructure", "a persistent provider blip is an infrastructure stop");
  assert.match(transient.result.message ?? "", /rate limited/);
  assert.ok(
    transient.events.some((e) => e.role === "note" && /failed transiently/.test(e.content)),
    "the blip was retried in the pod (ADR-0201)",
  );

  // A 429 whose Retry-After exceeds the cap is a quota/credits exhaustion, not a blip: it fails at once, with no in-pod
  // retry (ADR-0201). The proxy forwards the provider's Retry-After (in seconds); OpenCode surfaces it on the error.
  const quota = await runWithError({
    status: 502,
    body: JSON.stringify({ error: { type: "upstream_error", status: 429, message: "quota exceeded" } }),
    headers: { "retry-after": "2200000" },
  });
  assert.equal(quota.result.status, "failed");
  assert.match(quota.result.message ?? "", /quota exceeded/);
  assert.ok(
    !quota.events.some((e) => e.role === "note" && /failed transiently/.test(e.content)),
    "a quota exhaustion is terminal, never retried in the pod",
  );
});
