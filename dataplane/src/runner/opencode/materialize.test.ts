import assert from "node:assert/strict";
import { mkdtempSync, readFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";

import type { RunSpec } from "../../session/port.ts";
import { agentPermissions, inputIndexPrompt, materialize, readOnlyTools, subagentPermissions } from "./materialize.ts";
import { parseFrontmatter } from "../../testing/fake-opencode.ts";

const spec: RunSpec = {
  protocol: 1,
  namespace: "default",
  run: "run-1",
  task: { user: "do it" },
  maxSteps: 5,
  ttlSeconds: 60,
  model: { baseUrl: "http://proxy", name: "tier:coding" },
  tools: { baseUrl: "http://tools" },
  agent: { id: "planner", system: "system body", mode: "subagent", steps: 12, tools: ["read"] },
  skills: [{ id: "planning", description: "desc", instructions: "body" }],
  inputs: [{ type: "spec", description: "the spec", content: '{"a":1}' }],
};

test("materialize writes the OpenCode config and an input index, and bounds the prompt", () => {
  const dir = mkdtempSync(join(tmpdir(), "factory-mat-"));
  const m = materialize(dir, spec);

  const agent = parseFrontmatter(readFileSync(join(dir, m.agent.path), "utf8"));
  assert.equal(agent.body.trim(), "system body");
  assert.equal(agent.meta.mode, "subagent");
  assert.equal(agent.meta.steps, 12);

  const skill = parseFrontmatter(readFileSync(join(dir, m.skills[0]!.path), "utf8"));
  assert.equal(skill.meta.name, "planning");
  assert.equal(skill.meta.description, "desc");
  assert.equal(skill.body.trim(), "body");

  // A JSON input keeps a .json extension; the index names it; the prompt carries only the task + the index.
  assert.equal(m.inputs[0]!.path, ".factory/inputs/spec.json");
  assert.equal(readFileSync(join(dir, m.inputs[0]!.path), "utf8"), '{"a":1}');
  assert.match(m.prompt, /do it/);
  assert.match(m.prompt, /\.factory\/inputs\/spec\.json/);
  assert.match(m.prompt, /the spec/);
  assert.doesNotMatch(m.prompt, /"a":1/);
  assert.doesNotMatch(m.prompt, /body/);
});

test("inputIndexPrompt returns the bare task when there are no inputs", () => {
  assert.equal(inputIndexPrompt("task", []), "task");
});

test("materialize writes the item's repositories as a file and names them in the prompt (AC-M19-6)", () => {
  const dir = mkdtempSync(join(tmpdir(), "factory-mat-"));
  const m = materialize(dir, { ...spec, repositories: ["factory-demo", "other-repo"] });

  // The repositories are a file the agent can read, and the prompt names them so it uses the exact resource name.
  assert.equal(m.repositories, ".factory/repositories.json");
  assert.deepEqual(JSON.parse(readFileSync(join(dir, m.repositories!), "utf8")), {
    repositories: ["factory-demo", "other-repo"],
  });
  assert.match(m.prompt, /factory-demo/);
  assert.match(m.prompt, /<repository>/);
});

test("inputIndexPrompt names the repositories when there are no inputs", () => {
  const prompt = inputIndexPrompt("task", [], ["factory-demo"]);
  assert.match(prompt, /task/);
  assert.match(prompt, /factory-demo/);
});

test("agentPermissions denies by default, allows declared tools, and protects .git", () => {
  const rules = agentPermissions(["read", "shell", "publish_artifact"]);
  assert.deepEqual(rules[0], { action: "*", resource: "*", effect: "deny" });
  const allowed = rules.filter((r) => r.effect === "allow").map((r) => r.action);
  assert.ok(allowed.includes("read"));
  assert.ok(allowed.includes("shell"));
  assert.ok(allowed.includes("skill"));
  assert.ok(allowed.includes("finish"));
  // A declared MCP tool is allowed under OpenCode's namespaced effective name (ADR-0119 §2), while a native OpenCode
  // tool is not namespaced — so it gets no spurious `factory_<tool>` alias.
  assert.ok(allowed.includes("publish_artifact"));
  assert.ok(allowed.includes("factory_publish_artifact"));
  assert.ok(!allowed.includes("factory_read"));
  assert.ok(!allowed.includes("factory_shell"));
  assert.ok(rules.some((r) => r.action === "edit" && r.resource === "**/.git/**" && r.effect === "deny"));
});

test("agentPermissions always allows the factory's publish_artifact, whatever the declared tools", () => {
  // A release-manager declaring only shell/git/kubectl still owns a declared output; denying publish hung the run.
  const allowed = agentPermissions(["shell", "git"]).filter((r) => r.effect === "allow").map((r) => r.action);
  assert.ok(allowed.includes("publish_artifact"));
  assert.ok(allowed.includes("factory_publish_artifact"));
});

test("agentPermissions maps the write tool to the edit permission action (ADR-0121)", () => {
  // OpenCode's `write` tool asserts the `edit` permission action, so declaring `write` must allow `edit` — otherwise an
  // agent could call `write` and have it silently refused.
  const allowed = agentPermissions(["read", "write"]).filter((r) => r.effect === "allow").map((r) => r.action);
  assert.ok(allowed.includes("edit"), "declaring write must allow the edit action");
  assert.ok(!allowed.includes("write"), "write is a tool, not a permission action");
});

test("agentPermissions maps OpenCode's aliased/renamed native tools to their real action", () => {
  // OpenCode registers the shell tool as `shell` and rewrites a model's `bash` call to it, so a definition naming
  // `bash` must allow the `shell` action and not invent a `factory_bash` tool.
  const bash = agentPermissions(["read", "bash"]).filter((r) => r.effect === "allow").map((r) => r.action);
  assert.ok(bash.includes("shell"), "declaring bash must allow the shell action");
  assert.ok(!bash.includes("bash"), "bash is a tool name, not a permission action");
  assert.ok(!bash.includes("factory_bash"), "a native tool gets no factory_ alias");
  // OpenCode's `patch` tool asserts the `edit` action (like `write`).
  const patch = agentPermissions(["read", "patch"]).filter((r) => r.effect === "allow").map((r) => r.action);
  assert.ok(patch.includes("edit"), "declaring patch must allow the edit action");
  assert.ok(!patch.includes("factory_patch"));
});

test("readOnlyTools drops OpenCode's shell tool under either name (ADR-0170 §2)", () => {
  assert.deepEqual(readOnlyTools(["read", "shell", "edit"], true), ["read"]);
  assert.deepEqual(readOnlyTools(["read", "bash", "write"], true), ["read"]);
});

test("agentPermissions allows subagent only when the agent may launch one (AC-M16-7)", () => {
  const without = agentPermissions(["read"]).filter((r) => r.effect === "allow").map((r) => r.action);
  assert.ok(!without.includes("subagent"), "no subagent permission when none are delivered");
  const withSub = agentPermissions(["read"], ["code-researcher"]).filter((r) => r.effect === "allow").map((r) => r.action);
  assert.ok(withSub.includes("subagent"));
});

test("a subagent gets no subagent/finish permission (one level of delegation, AC-M16-7)", () => {
  const actions = subagentPermissions(["read", "grep"]).filter((r) => r.effect === "allow").map((r) => r.action);
  assert.ok(actions.includes("skill"));
  assert.ok(actions.includes("read"));
  assert.ok(!actions.includes("subagent"));
  assert.ok(!actions.includes("finish"));
});

test("materialize writes each subagent as OpenCode config (AC-M16-7)", () => {
  const dir = mkdtempSync(join(tmpdir(), "factory-mat-"));
  const m = materialize(dir, {
    ...spec,
    agent: { id: "planner", system: "primary body", mode: "primary", steps: 5, tools: ["read"] },
    subagents: [{ id: "code-researcher", system: "researcher body", mode: "subagent", steps: 5, tools: ["grep"] }],
  });

  assert.deepEqual(m.subagents.map((s) => s.id), ["code-researcher"]);
  const child = parseFrontmatter(readFileSync(join(dir, m.subagents[0]!.path), "utf8"));
  assert.equal(child.meta.mode, "subagent");
  assert.equal(child.body.trim(), "researcher body");
});

// AC-M34-5: a markdown output's content contract is stated in the run's prompt.
test("AC-M34-5: the prompt states a markdown output's required diagrams", () => {
  const p = inputIndexPrompt("Design it.", [], [], [{ type: "domain-model", format: "markdown", requirements: ["a ```mermaid diagram of the domain (one of: classDiagram)"] }]);
  assert.match(p, /The "domain-model" artifact must contain:\n- a ```mermaid diagram of the domain/);
});
