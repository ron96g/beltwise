import assert from "node:assert/strict";
import { mkdtempSync, readFileSync, existsSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";

import { finishTool, OpenCodeRunner } from "../../src/runner/opencode/host.ts";
import type { RunContext } from "../../src/runner/port.ts";
import type { RunResult, RunSpec } from "../../src/session/port.ts";
import { FakeControlPlane } from "../../src/testing/fake-controlplane.ts";
import { FakeOpenCodeRuntime, parseFrontmatter, type FakeStep } from "../../src/testing/fake-opencode.ts";

/**
 * Acceptance tests for the data plane's OpenCode host (M16 slice 2, ADR-0118). They exercise the public surface — the
 * `Runner` port, the model proxy and the tool surface (the fake control plane) — not the implementation. AC-M16-1/2/4
 * belong to the control plane (delivery); these prove the data-plane behaviour of the delivered agent/skills/inputs.
 */

const AGENT_SYSTEM = "AGENT-BODY: You are the planner. Produce a plan.";
const TASK = "TASK: produce the implementation plan.";
const SKILL_INSTRUCTIONS = "SECRET-SKILL-BODY: when planning, enumerate risks and decisions.";
const INPUT_CONTENT = "SECRET-INPUT-CONTENT: the approved specification body.";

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
    agent: { id: "planner", system: AGENT_SYSTEM, mode: "primary", steps: 40, tools: ["read", "publish_artifact"] },
    skills: [{ id: "planning", description: "Synthesize an implementation plan", instructions: SKILL_INSTRUCTIONS }],
    inputs: [{ type: "spec", description: "the approved specification", content: INPUT_CONTENT }],
    repositories: ["factory-demo"],
    outputs: [{ type: "implementation-plan", format: "json", schema: { type: "object" } }],
  };
}

/** Drives the host through the port with a scripted fake OpenCode and a fake control plane. */
async function run(script: FakeStep[], overrides: Partial<RunSpec> = {}): Promise<{
  result: RunResult;
  runtime: FakeOpenCodeRuntime;
  controlPlane: FakeControlPlane;
  directory: string;
  events: { seq: number; role: string; content: string }[];
}> {
  const controlPlane = new FakeControlPlane();
  const baseUrl = await controlPlane.listen();
  const runtime = new FakeOpenCodeRuntime(script);
  const runner = new OpenCodeRunner({ runtime });
  const directory = mkdtempSync(join(tmpdir(), "factory-session-"));
  const context: RunContext = { directory };
  const events: { seq: number; role: string; content: string }[] = [];

  const result = await runner.run({ ...runSpec(baseUrl), ...overrides }, { modelToken: "m", toolToken: "t" }, {
    event: async (event) => void events.push(event),
  }, context);

  await controlPlane.close();
  return { result, runtime, controlPlane, directory, events };
}

const finishStep: FakeStep = {
  finish: { summary: "the plan is ready", artifacts: [{ type: "implementation-plan", content: '{"summary":"plan"}' }] },
};

/** A run whose primary may launch the `code-researcher` subagent (ADR-0118 §6, AC-M16-7). */
const SUBAGENT_SYSTEM = "SUBAGENT-BODY: You are the code researcher.";
const CHILD_CONTEXT = "SECRET-CHILD-CONTEXT: the subagent's own exploration.";
const REPORT = "REPORT: the answer is in file.ts:12 (found on demand).";

function subagentRunSpec(baseUrl: string): RunSpec {
  return {
    ...runSpec(baseUrl),
    agent: { id: "planner", system: AGENT_SYSTEM, mode: "primary", steps: 40, tools: ["read", "publish_artifact"] },
    subagents: [{ id: "code-researcher", system: SUBAGENT_SYSTEM, mode: "subagent", steps: 40, tools: ["read", "grep"] }],
  };
}

/** Drives the host with the subagent-capable spec. */
async function runWithSubagents(script: FakeStep[]): Promise<{
  result: RunResult;
  runtime: FakeOpenCodeRuntime;
  controlPlane: FakeControlPlane;
  directory: string;
  events: { seq: number; role: string; content: string }[];
}> {
  const controlPlane = new FakeControlPlane();
  const baseUrl = await controlPlane.listen();
  const runtime = new FakeOpenCodeRuntime(script);
  const runner = new OpenCodeRunner({ runtime });
  const directory = mkdtempSync(join(tmpdir(), "factory-session-"));
  const events: { seq: number; role: string; content: string }[] = [];

  const result = await runner.run(subagentRunSpec(baseUrl), { modelToken: "m", toolToken: "t" }, {
    event: async (event) => void events.push(event),
  }, { directory });

  await controlPlane.close();
  return { result, runtime, controlPlane, directory, events };
}

// AC-M16-7: a primary agent launches a subagent; the child runs in a fresh session and returns only its report, so the
// child's full context never enters the parent's prompt, while the parent's transcript records the delegation (rule 14,
// ADR-0118 §6).
test("AC-M16-7: a primary launches a subagent and only its report returns to the parent", async () => {
  const { result, runtime, controlPlane, directory, events } = await runWithSubagents([
    { subagent: { agent: "code-researcher", report: REPORT, context: CHILD_CONTEXT } },
    finishStep,
  ]);

  assert.equal(result.status, "succeeded");

  // The subagent was materialized as OpenCode config with `mode: subagent`, and the primary's permissions allow it to
  // launch a subagent (ADR-0118 §6/§7).
  const primary = parseFrontmatter(readFileSync(join(directory, ".opencode/agents/planner.md"), "utf8"));
  assert.ok(
    (primary.meta.permissions as { action: string; effect: string }[]).some(
      (r) => r.action === "subagent" && r.effect === "allow",
    ),
    "the primary may launch a subagent",
  );
  const child = parseFrontmatter(readFileSync(join(directory, ".opencode/agents/code-researcher.md"), "utf8"));
  assert.equal(child.meta.mode, "subagent");
  assert.match(child.body, /SUBAGENT-BODY: You are the code researcher/);
  // A subagent is one level of delegation: it may not itself launch a subagent, nor call `finish` (ADR-0118 §6).
  const childActions = (child.meta.permissions as { action: string; effect: string }[])
    .filter((r) => r.effect === "allow")
    .map((r) => r.action);
  assert.ok(!childActions.includes("subagent"), "a subagent may not launch another subagent");
  assert.ok(!childActions.includes("finish"), "a subagent does not call finish");

  // The child ran in a fresh session: only its report entered the parent's conversation.
  assert.deepEqual(runtime.launchedSubagents, [{ agent: "code-researcher", report: REPORT }]);
  const afterDelegation = controlPlane.modelRequests[1]!;
  assert.match(afterDelegation, /REPORT: the answer is in file\.ts:12/);
  assert.doesNotMatch(afterDelegation, /SECRET-CHILD-CONTEXT/);
  assert.doesNotMatch(afterDelegation, /SUBAGENT-BODY/);

  // The parent's transcript records the delegation (rule 14).
  assert.ok(
    events.some((e) => e.role === "tool-call" && /"subagent"/.test(e.content)),
    "the subagent delegation was recorded",
  );
});


test("AC-M16-5: the prompt sent to the model is the agent's body, the task and the input index only", async () => {
  const { result, controlPlane, directory } = await run([finishStep]);

  // The run reached the model proxy (rule 17) and the model request is what the factory sent.
  assert.ok(controlPlane.modelCalls >= 1, "the run reached the model proxy");
  const body = controlPlane.modelRequests[0]!;
  const messages = (JSON.parse(body) as { messages: { role: string; content: string }[] }).messages;
  const prompt = messages.map((m) => m.content).join("\n");

  // It carries the agent's body (the Agent CR's body is the system prompt), the task and the input index.
  assert.match(prompt, /AGENT-BODY: You are the planner/);
  assert.match(prompt, /TASK: produce the implementation plan\./);
  assert.match(prompt, /\.factory\/inputs\/spec\.md/);
  assert.match(prompt, /the approved specification/);
  // It names the item's repositories, so the agent uses the exact resource name in a readiness-check identity (AC-M19-6).
  assert.match(prompt, /factory-demo/);
  assert.ok(existsSync(join(directory, ".factory/repositories.json")), "the repositories file exists");

  // It carries neither a skill body nor an input's content (no prefilled context).
  assert.doesNotMatch(prompt, /SECRET-SKILL-BODY/);
  assert.doesNotMatch(prompt, /SECRET-INPUT-CONTENT/);

  // The agent was materialized as OpenCode config: its body is the prompt, its mode/steps/permissions are the factory's.
  const agent = parseFrontmatter(readFileSync(join(directory, ".opencode/agents/planner.md"), "utf8"));
  assert.match(agent.body, /AGENT-BODY: You are the planner/);
  assert.equal(agent.meta.mode, "primary");
  assert.equal(agent.meta.steps, 40);
  assert.deepEqual(agent.meta.permissions, [
    { action: "*", resource: "*", effect: "deny" },
    { action: "skill", resource: "*", effect: "allow" },
    { action: "finish", resource: "*", effect: "allow" },
    { action: "publish_artifact", resource: "*", effect: "allow" },
    { action: "factory_publish_artifact", resource: "*", effect: "allow" },
    { action: "read", resource: "*", effect: "allow" },
    { action: "edit", resource: ".git", effect: "deny" },
    { action: "edit", resource: ".git/*", effect: "deny" },
    { action: "edit", resource: ".git/**", effect: "deny" },
    { action: "edit", resource: "**/.git", effect: "deny" },
    { action: "edit", resource: "**/.git/*", effect: "deny" },
    { action: "edit", resource: "**/.git/**", effect: "deny" },
  ]);

  // The skill was materialized with the description advertised; the instructions are the body, not the prompt.
  const skill = readFileSync(join(directory, ".opencode/skills/planning/SKILL.md"), "utf8");
  assert.match(skill, /description: "Synthesize an implementation plan"/);
  assert.match(skill, /SECRET-SKILL-BODY/);

  // The input was written as a file with a short index; the index is the only input text in the prompt.
  assert.ok(existsSync(join(directory, ".factory/inputs/spec.md")), "the input file exists");
  assert.equal(readFileSync(join(directory, ".factory/inputs/spec.md"), "utf8"), INPUT_CONTENT);
  const index = JSON.parse(readFileSync(join(directory, ".factory/inputs/index.json"), "utf8")) as {
    inputs: { type: string; path: string; description?: string }[];
  };
  assert.deepEqual(index.inputs, [{ type: "spec", path: ".factory/inputs/spec.md", description: "the approved specification" }]);

  assert.equal(result.status, "succeeded");
});

test("AC-M16-3: a skill's body loads just in time via the skill tool, never inlined in the prompt", async () => {
  const { runtime, controlPlane } = await run([{ skill: "planning" }, finishStep]);

  // Only id/name/description are advertised; the instructions are not advertised.
  assert.deepEqual(runtime.advertisedSkills, [
    { id: "planning", name: "planning", description: "Synthesize an implementation plan" },
  ]);

  // The first model request (before the skill tool is called) has no skill body.
  const first = controlPlane.modelRequests[0]!;
  assert.doesNotMatch(first, /SECRET-SKILL-BODY/);

  // The body appears only after the model calls the skill tool — progressive disclosure (ADR-0118 §3).
  assert.ok(controlPlane.modelRequests.length >= 2, "a second model request followed the skill tool call");
  const second = controlPlane.modelRequests[1]!;
  assert.match(second, /SECRET-SKILL-BODY/);

  // The skill tool call is recorded to the transcript (rule 14).
  assert.ok(
    runtime.reported.some((e) => e.role === "tool-call" && /"skill"/.test(e.content)),
    "the skill tool call was recorded",
  );
});

// AC-M17-4: the outcome a run reports in its accepted `finish` payload reaches the run's result (and so the control
// plane's `status.result.outcome`, which a decision/step gate routes on, ADR-0117 §3/§4). A run that reports none
// carries no outcome — the missing verdict is never invented.
test("AC-M17-4: a run's reported outcome reaches its result", async () => {
  const accepted = await run([
    { finish: { summary: "triaged", outcome: "accept", artifacts: [{ type: "implementation-plan", content: '{"summary":"plan"}' }] } },
  ]);
  assert.equal(accepted.result.status, "succeeded");
  assert.equal(accepted.result.outcome, "accept");

  // A finish that reports no outcome leaves the result without one (a step that declares outcomes then fails visibly).
  const none = await run([finishStep]);
  assert.equal(none.result.status, "succeeded");
  assert.equal(none.result.outcome, undefined);
});

// AC-M16-9: the finish contract is minimal and unambiguous — a summary is required, the outcome is required only when
// the step declares outcomes (and must be one of them), and artifacts are optional (the agent publishes them with
// publish_artifact, so a payload never repeats them) (ADR-0118 §2).
test("AC-M16-9: finish requires a summary, an outcome only when the step declares one, and no artifacts", async () => {
  // A summary-only finish is accepted; the run does not have to report its published artifacts again.
  const plain = await run([finishStep]);
  assert.equal(plain.result.status, "succeeded");

  // A step that declares outcomes must report one of them: a missing outcome is rejected and the rejection is fed back.
  const missing = await run([{ finish: { summary: "done" } }], { outcomes: ["accept", "reject"] });
  assert.equal(missing.result.status, "failed");
  assert.ok(
    missing.runtime.reported.some((e) => /finish rejected/.test(e.content) && /outcome is required/.test(e.content)),
    "a missing outcome is rejected with a clear message",
  );

  // An outcome outside the declared list is rejected too; a declared one is accepted.
  const bogus = await run([{ finish: { summary: "done", outcome: "maybe" } }], { outcomes: ["accept", "reject"] });
  assert.equal(bogus.result.status, "failed");
  assert.ok(bogus.runtime.reported.some((e) => /"maybe" is not one of/.test(e.content)), "the bogus outcome is named");

  const ok = await run([{ finish: { summary: "done", outcome: "accept" } }], { outcomes: ["accept", "reject"] });
  assert.equal(ok.result.status, "succeeded");
  assert.equal(ok.result.outcome, "accept");

  // The finish tool's description states the one protocol: publish with publish_artifact, then finish once with a
  // summary (and the outcome when asked) — the tool and the artifact tool never overlap (AC-M16-9).
  const tool = finishTool([{ type: "implementation-plan", format: "json" }], ["accept"]);
  assert.match(tool.description, /publish_artifact/);
  assert.match(tool.description, /exactly once/);
  assert.match(tool.description, /"accept"/);
});

// AC-M16-8: a run that publishes its declared outputs and then calls finish ends succeeded — the artifacts published
// through the factory's MCP tool are the path, and the run's completion is deterministic.
test("AC-M16-8: a run that publishes its outputs and calls finish succeeds", async () => {
  const { result, controlPlane } = await run([
    { tool: "publish_artifact", arguments: { artifactType: "implementation-plan", content: '{"summary":"plan"}' } },
    finishStep,
  ]);
  assert.equal(result.status, "succeeded");
  assert.deepEqual(controlPlane.toolCalls, ["publish_artifact"]);
  assert.ok(result.artifacts?.some((a) => a.type === "implementation-plan"), "the run reports its artifact draft");
});

// AC-M16-8: a run that publishes its outputs but never calls finish ends failed with a clear message — the run ends
// deterministically, never at an arbitrary stop.
test("AC-M16-8: a run that never calls finish fails with a clear message", async () => {
  const { result } = await run(
    [
      { tool: "publish_artifact", arguments: { artifactType: "implementation-plan", content: '{"summary":"plan"}' } },
      { tool: "glob", arguments: { pattern: "**/*.ts" } },
    ],
    { maxSteps: 2 },
  );
  assert.equal(result.status, "failed");
  assert.match(result.message ?? "", /never calls finish|without calling finish|budget/);
});

// AC-M16-8: the step budget is enforced — at `maxSteps` the run gets one final wrap-up turn that asks the agent to
// finish, and if it still does not, the run fails clearly rather than running past its budget (ADR-0118 §2).
test("AC-M16-8: the budget is enforced with a final wrap-up turn", async () => {
  // A script longer than the budget that never finishes: the fake models the host's wrap-up turn at `maxSteps`.
  const { result, runtime } = await run(
    [
      { tool: "glob", arguments: { pattern: "a" } },
      { tool: "glob", arguments: { pattern: "b" } },
      { tool: "glob", arguments: { pattern: "c" } },
    ],
    { maxSteps: 2 },
  );
  assert.equal(result.status, "failed");
  assert.match(result.message ?? "", /budget without calling finish/);
  // The wrap-up prompt was sent (the run was asked to wrap up and finish), and the run stopped at the budget.
  assert.ok(
    runtime.reported.some((e) => e.role === "user" && /reached your step budget/.test(e.content)),
    "the run was asked to wrap up and finish",
  );
  assert.ok(runtime.steps <= 3, `the run stopped near its budget, took ${runtime.steps} step(s)`);
});
