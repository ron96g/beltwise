import { mkdirSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";

import type { Output, RunSpec, Skill } from "../../session/port.ts";
import { FACTORY_MCP_SERVER } from "./runtime.ts";

/**
 * Materializes the delivered agent, skills and inputs into the session directory as OpenCode configuration
 * (ADR-0118 §1/§3/§4/§8). The factory never inlines a definition into a prompt: the agent's body becomes
 * `.opencode/agents/<id>.md`, each skill becomes `.opencode/skills/<id>/SKILL.md` (description advertised, instructions
 * loaded just in time), and each input becomes a file with a short index. The run's prompt is the task plus that index.
 */

/** The factory-owned input directory inside the session (ADR-0118 §4). */
export const INPUT_DIR = ".factory/inputs";
/** The factory-owned agent config directory OpenCode discovers (ADR-0118 §1). */
export const AGENT_DIR = ".opencode/agents";
/** The factory-owned skill config directory OpenCode discovers (ADR-0118 §1). */
export const SKILL_DIR = ".opencode/skills";
/** The factory-owned repositories file inside the session (ADR-0114 §3). */
export const REPOSITORIES_FILE = ".factory/repositories.json";

export interface MaterializedAgent {
  id: string;
  /** Path relative to the session directory. */
  path: string;
}
export interface MaterializedSkill {
  id: string;
  path: string;
}
export interface MaterializedInput {
  type: string;
  name?: string;
  path: string;
  description?: string;
}

export interface Materialized {
  directory: string;
  agent: MaterializedAgent;
  /** The subagents the primary may launch, each written as `.opencode/agents/<id>.md` (ADR-0118 §6). */
  subagents: MaterializedAgent[];
  skills: MaterializedSkill[];
  inputs: MaterializedInput[];
  /** The input index path, relative to the session directory. */
  index: string;
  /** The item's repositories file path, relative to the session directory; absent when none were delivered. */
  repositories?: string;
  /** The run's user prompt: the task plus the input index (never a skill body or an input's content). */
  prompt: string;
}

/** Permission rules the factory sets on the agent (ADR-0118 §2/§7). The workspace cannot widen these. */
export interface PermissionRule {
  action: string;
  resource: string;
  effect: "allow" | "deny";
}

const DENY_ALL: PermissionRule = { action: "*", resource: "*", effect: "deny" };
const allow = (action: string): PermissionRule => ({ action, resource: "*", effect: "allow" });
/** `.git` is never written, at any depth (the last matching rule wins). */
const PROTECTED: readonly PermissionRule[] = [".git", ".git/*", ".git/**", "**/.git", "**/.git/*", "**/.git/**"].map(
  (resource) => ({ action: "edit", resource, effect: "deny" as const }),
);

/**
 * OpenCode's native tools (ADR-0119 §3), mapped to the **permission action** each one asserts. The names are OpenCode's
 * own tool names — its plugin ids are `opencode.tool.<name>` — and the action is the tool's `options.permission`, which
 * defaults to the tool's name. Two tools assert an action other than their name: `write`, `edit` and `patch` all assert
 * `edit`. `bash` is not a tool of its own: OpenCode registers the shell tool as `shell` and its input-repair plugin
 * rewrites a model's `bash`/`Bash` call to `shell`, so a definition that names `bash` means the `shell` tool and the
 * `shell` action. A declared tool in this set is **not** namespaced by the factory's MCP server, so it gets no
 * `factory_<tool>` permission (the factory's own MCP tools, e.g. `publish_artifact`, are not native, so they do).
 */
const NATIVE_TOOL_ACTIONS: ReadonlyMap<string, string> = new Map([
  ["read", "read"],
  ["grep", "grep"],
  ["glob", "glob"],
  ["edit", "edit"],
  ["write", "edit"],
  ["patch", "edit"],
  ["shell", "shell"],
  ["bash", "shell"],
  ["webfetch", "webfetch"],
  ["websearch", "websearch"],
  ["todo", "todo"],
  ["question", "question"],
  ["subagent", "subagent"],
  ["skill", "skill"],
  ["artifact", "artifact"],
  ["automation", "automation"],
  ["cd", "cd"],
  ["machine", "machine"],
  ["execute", "execute"],
]);
const NATIVE_TOOLS: ReadonlySet<string> = new Set(NATIVE_TOOL_ACTIONS.keys());

/** The permission action a declared tool asserts: a native tool's action, or the tool's own name (a factory MCP tool). */
const permissionAction = (tool: string): string => NATIVE_TOOL_ACTIONS.get(tool) ?? tool;

/**
 * The permission rules the factory sets on an agent: deny everything, allow the declared tools (plus the factory's MCP
 * tools under their namespaced effective name, `skill` so progressive disclosure works and `finish` so the run can end),
 * and protect `.git`. The factory's rules are authoritative — the workspace's own `.opencode` definitions cannot widen
 * them (ADR-0118 §7).
 *
 * `subagents` are the agent ids this agent may launch: when any are delivered, the `subagent` action is allowed so the
 * primary can delegate to a fresh child session (ADR-0118 §6). A subagent gets none (one level of delegation).
 */
/** Tools that change the checkout or run commands; a read-only run's agents never get them (ADR-0170 §2). `shell` is
 * OpenCode's shell tool (a definition may name it `bash`, OpenCode's alias for the same tool), so both are listed. */
export const WRITE_TOOLS: ReadonlySet<string> = new Set(["edit", "write", "patch", "multiedit", "apply_patch", "shell", "bash"]);

/** readOnlyTools drops the writing tools from a declared tool list when the run is read-only. */
export function readOnlyTools(tools: readonly string[], readOnly: boolean | undefined): string[] {
  return readOnly ? tools.filter((t) => !WRITE_TOOLS.has(t)) : [...tools];
}

export function agentPermissions(tools: readonly string[], subagents: readonly string[] = []): PermissionRule[] {
  // `skill` (progressive disclosure), `finish` (the run's end contract) and `execute` (Code Mode, through which the
  // factory's MCP tools may be reached) are always allowed; the rest come from the agent's declared tools.
  // `publish_artifact` is the factory's authority for a run's declared outputs, so every primary may call it whatever
  // its declared tools: without it a run with outputs can never publish them. The factory still refuses a type the run
  // did not declare.
  const allowed = new Set<string>(["skill", "finish", "publish_artifact", `${FACTORY_MCP_SERVER}_publish_artifact`]);
  if (subagents.length) allowed.add("subagent");
  for (const tool of tools) {
    allowed.add(permissionAction(tool));
    // The factory's MCP tools are namespaced by OpenCode (`<server>_<tool>`), and their permission action is that
    // effective name (ADR-0119 §2). A native OpenCode tool is not namespaced, so it gets no `factory_` alias.
    if (!NATIVE_TOOLS.has(tool)) allowed.add(`${FACTORY_MCP_SERVER}_${tool}`);
  }
  return [DENY_ALL, ...[...allowed].map(allow), ...PROTECTED];
}

/**
 * The permission rules the factory sets on a **subagent**: deny everything, allow its declared tools and `skill`, and
 * protect `.git`. It never gets `subagent` (one level of delegation) or `finish` (only the parent reports the run's
 * result, ADR-0118 §6).
 */
export function subagentPermissions(tools: readonly string[]): PermissionRule[] {
  const allowed = new Set<string>(["skill"]);
  for (const tool of tools) {
    allowed.add(permissionAction(tool));
    if (!NATIVE_TOOLS.has(tool)) allowed.add(`${FACTORY_MCP_SERVER}_${tool}`);
  }
  return [DENY_ALL, ...[...allowed].map(allow), ...PROTECTED];
}

function yamlValue(value: unknown): string {
  if (typeof value === "string") return JSON.stringify(value);
  if (typeof value === "number" || typeof value === "boolean") return String(value);
  return JSON.stringify(value);
}

/** A minimal block-YAML frontmatter emitter for the flat/one-level shapes the config needs (no YAML dependency). */
function frontmatter(fields: Record<string, unknown>): string {
  const lines: string[] = ["---"];
  for (const [key, value] of Object.entries(fields)) {
    if (value === undefined) continue;
    if (Array.isArray(value)) {
      lines.push(`${key}:`);
      for (const item of value) {
        if (item && typeof item === "object") {
          Object.entries(item as Record<string, unknown>).forEach(([k, v], i) => {
            lines.push(`${i === 0 ? "  - " : "    "}${k}: ${yamlValue(v)}`);
          });
        } else {
          lines.push(`  - ${yamlValue(item)}`);
        }
      }
    } else {
      lines.push(`${key}: ${yamlValue(value)}`);
    }
  }
  lines.push("---");
  return lines.join("\n");
}

const write = (path: string, content: string) => {
  mkdirSync(dirname(path), { recursive: true });
  writeFileSync(path, content, "utf8");
};

/** A filesystem-safe file name for an input/agent/skill id. */
function safeName(id: string): string {
  return id.replace(/[^a-zA-Z0-9._-]/g, "-");
}

/** The extension for an input file, so the agent's `read` sees a sensible file (JSON where the content is JSON). */
function inputExtension(content: string): string {
  try {
    JSON.parse(content);
    return "json";
  } catch {
    return "md";
  }
}

/**
 * The run's prompt: the task plus a short index of the inputs (path + one line each), and the item's repository names
 * so the agent can name the right one in a readiness-check identity (ADR-0114 §3). It carries **no** skill body and
 * **no** input content (ADR-0118 §4/§8) — the agent reads what it needs with its tools.
 */
export function inputIndexPrompt(
  task: string,
  inputs: MaterializedInput[],
  repositories: readonly string[] = [],
  outputs: readonly Output[] = [],
): string {
  const sections = [task];
  if (repositories.length) {
    sections.push(
      "This item works on these repositories. Use the exact repository name as the `<repository>` part of a " +
        `readiness-check identity: ${repositories.join(", ")}.`,
    );
  }
  if (inputs.length) {
    const listing = inputs
      .map((i) => `- ${i.name ? `${i.type} (${i.name})` : i.type}: ${i.path}${i.description ? ` — ${i.description}` : ""}`)
      .join("\n");
    sections.push(
      `Inputs for this run are available as files (read the ones you need; their contents are not included here):\n${listing}`,
    );
  }
  // A markdown output's content contract (ADR-0146): publish_artifact refuses an artifact that misses one.
  const required = outputs.filter((o) => o.requirements?.length);
  if (required.length) {
    sections.push(
      required.map((o) => `The "${o.type}" artifact must contain:\n${o.requirements!.map((r) => `- ${r}`).join("\n")}`).join("\n\n"),
    );
  }
  return sections.join("\n\n");
}

/** Writes one skill as `.opencode/skills/<id>/SKILL.md` (ADR-0118 §3). */
export function materializeSkill(directory: string, skill: Skill, put: (path: string, content: string) => void = write): MaterializedSkill {
  const rel = join(SKILL_DIR, safeName(skill.id), "SKILL.md");
  put(
    join(directory, rel),
    `${frontmatter({ name: skill.id, description: skill.description })}\n${skill.instructions}\n`,
  );
  return { id: skill.id, path: rel };
}

/** How to materialize: `write: false` only computes the paths and the prompt (the files were written before — a
 * discussion pod's init step writes them into what the runner then mounts read-only, ADR-0187 Q7). */
export interface MaterializeOptions {
  write?: boolean;
}

/**
 * Materializes the whole run into `directory` and returns the paths plus the run's prompt. Idempotent: re-running
 * overwrites the factory's config with the same content.
 */
export function materialize(directory: string, spec: RunSpec, options: MaterializeOptions = {}): Materialized {
  const put = options.write === false ? () => {} : write;
  const subagents = spec.subagents ?? [];
  const agentRel = join(AGENT_DIR, `${safeName(spec.agent.id)}.md`);
  put(
    join(directory, agentRel),
    `${frontmatter({
      mode: spec.agent.mode ?? "primary",
      steps: spec.agent.steps ?? spec.maxSteps,
      permissions: agentPermissions(readOnlyTools(spec.agent.tools ?? [], spec.readOnly), subagents.map((s) => s.id)),
    })}\n${spec.agent.system}\n`,
  );

  // Each subagent the primary may launch is written as `.opencode/agents/<id>.md` with `mode: subagent`, so OpenCode
  // discovers it and the primary can start it in a fresh child session (ADR-0118 §6).
  const materializedSubagents = subagents.map((sub) => {
    const rel = join(AGENT_DIR, `${safeName(sub.id)}.md`);
    put(
      join(directory, rel),
      `${frontmatter({
        mode: sub.mode ?? "subagent",
        steps: sub.steps ?? spec.maxSteps,
        permissions: subagentPermissions(readOnlyTools(sub.tools ?? [], spec.readOnly)),
      })}\n${sub.system}\n`,
    );
    return { id: sub.id, path: rel };
  });

  const skills = (spec.skills ?? []).map((skill) => materializeSkill(directory, skill, put));

  const inputs: MaterializedInput[] = [];
  for (const input of spec.inputs ?? []) {
    const rel = join(INPUT_DIR, `${safeName(input.name ?? input.type)}.${inputExtension(input.content)}`);
    put(join(directory, rel), input.content);
    inputs.push({ type: input.type, ...(input.name ? { name: input.name } : {}), path: rel, description: input.description });
  }
  const indexRel = join(INPUT_DIR, "index.json");
  put(join(directory, indexRel), `${JSON.stringify({ inputs }, null, 2)}\n`);

  // The item's repositories (ADR-0114 §3): write them as a file the agent can read, and name them in the prompt so it
  // knows the exact resource names to use in a readiness-check identity (never inventing one from the checkout).
  const repositories = spec.repositories ?? [];
  let repositoriesRel: string | undefined;
  if (repositories.length) {
    repositoriesRel = REPOSITORIES_FILE;
    put(join(directory, repositoriesRel), `${JSON.stringify({ repositories }, null, 2)}\n`);
  }

  return {
    directory,
    agent: { id: spec.agent.id, path: agentRel },
    subagents: materializedSubagents,
    skills,
    inputs,
    index: indexRel,
    repositories: repositoriesRel,
    prompt: inputIndexPrompt(spec.task.user, inputs, repositories, spec.outputs ?? []),
  };
}
