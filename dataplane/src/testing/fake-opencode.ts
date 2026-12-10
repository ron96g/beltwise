import { readFileSync, readdirSync } from "node:fs";
import { join } from "node:path";

import { AGENT_DIR, SKILL_DIR } from "../runner/opencode/materialize.ts";
import type { OpenCodeRunOutcome, OpenCodeRunRequest, OpenCodeRuntime } from "../runner/opencode/runtime.ts";
import { WRAP_UP_PROMPT } from "../runner/opencode/runtime.ts";
import type { RuntimeEvent } from "../session/port.ts";

/**
 * A hermetic test double for the OpenCode host (the "fake OpenCode" of the boundary). It reads the config the host
 * materialized (`.opencode/agents`, `.opencode/skills`) exactly as OpenCode does — the agent's body becomes the system
 * prompt, skills are advertised by id/name/description only, and a skill's body enters the conversation only when the
 * `skill` tool is called (progressive disclosure, ADR-0118 §3). It drives a scripted sequence of model steps so a test
 * can assert the prompt the model received. Never wired in a real deployment.
 */

export type FakeStep =
  | { skill: string }
  | { tool: string; arguments?: Record<string, unknown> }
  | { subagent: { agent: string; report: string; context?: string } }
  | { finish: Record<string, unknown> }
  /** One model step with several tool calls OpenCode runs concurrently (tools and/or finish), ADR-0176 §1. */
  | { parallel: ({ tool: string; arguments?: Record<string, unknown> } | { finish: Record<string, unknown> })[] };

/** One model request the fake assembled: the system prompt and the flattened conversation. */
export interface ModelRequest {
  system: string;
  messages: string;
}

interface DiscoveredSkill {
  id: string;
  name: string;
  description?: string;
  body: string;
}

export class FakeOpenCodeRuntime implements OpenCodeRuntime {
  /** Every model request, in order, so a test can assert what the model saw (AC-M16-5). */
  readonly requests: ModelRequest[] = [];
  /** The skills advertised to the model — id/name/description only, never the body (AC-M16-3). */
  readonly advertisedSkills: { id: string; name: string; description?: string }[] = [];
  /** Tool-surface calls the fake made. */
  readonly toolCalls: { name: string; arguments: Record<string, unknown> }[] = [];
  /** Subagents the fake launched, in order: the child's fresh session never enters the parent's conversation (AC-M16-7). */
  readonly launchedSubagents: { agent: string; report: string }[] = [];
  /** Events the fake reported to the host. */
  readonly reported: RuntimeEvent[] = [];
  steps = 0;
  private readonly script: FakeStep[];
  private seq = 0;

  constructor(script: FakeStep[]) {
    this.script = script;
  }

  async run(request: OpenCodeRunRequest): Promise<OpenCodeRunOutcome> {
    const agent = readAgent(request.directory, request.agent);
    const skills = readSkills(request.directory);
    this.advertisedSkills.push(...skills.map((s) => ({ id: s.id, name: s.name, description: s.description })));

    const emit = async (role: string, content: string): Promise<void> => {
      const event: RuntimeEvent = { seq: ++this.seq, role, content };
      this.reported.push(event);
      await request.report(event);
    };

    const conversation: string[] = [`user: ${request.prompt}`];
    // Model the host's deterministic loop: at the step budget, one final wrap-up turn asks the agent to `finish`; if it
    // still does not, the run ends (never runs past its budget, ADR-0118 §2).
    let wrapped = false;
    for (const step of this.script) {
      if (this.steps >= request.maxSteps) {
        if (wrapped) break;
        wrapped = true;
        await emit("user", WRAP_UP_PROMPT);
      }
      this.steps++;
      this.requests.push({ system: agent.body, messages: conversation.join("\n") });
      // The model request goes through the factory proxy with the run-scoped token (rule 17); the fake control plane
      // captures the body, so a test can assert exactly what the model saw.
      await this.callModelProxy(request, agent.body, conversation);
      await emit("note", `model step ${this.steps}`);

      if ("skill" in step) {
        const skill = skills.find((s) => s.id === step.skill);
        const body = skill ? skill.body : `skill "${step.skill}" not found`;
        await emit("tool-call", JSON.stringify({ tool: "skill", arguments: { id: step.skill } }));
        conversation.push(`assistant: I will load the "${step.skill}" skill.`);
        conversation.push(`tool (skill): ${body}`);
        await emit("tool-result", body);
      } else if ("subagent" in step) {
        // The primary delegates to a subagent: OpenCode starts a fresh child session and returns only its report, so the
        // child's full context never enters the parent's conversation (ADR-0118 §6, AC-M16-7).
        const { agent, report } = step.subagent;
        this.launchedSubagents.push({ agent, report });
        await emit("tool-call", JSON.stringify({ tool: "subagent", arguments: { agent } }));
        await emit("note", `subagent ${agent} started in a child session (fresh context)`);
        conversation.push(`assistant: I delegated to the ${agent} subagent.`);
        conversation.push(`tool (subagent): ${report}`);
        await emit("tool-result", report);
      } else if ("parallel" in step) {
        // Like OpenCode, the step's calls start together; an accepted finish ends the run at once — a call still pending
        // is abandoned, as when the session is removed. `finish` is not held for the others (ADR-0176 §2: the factory's
        // recorded-output check is the authority).
        let finished: Record<string, unknown> | undefined;
        await Promise.all(
          step.parallel.map(async (call) => {
            if ("tool" in call) {
              const args = call.arguments ?? {};
              this.toolCalls.push({ name: call.tool, arguments: args });
              await emit("tool-call", JSON.stringify({ tool: call.tool, arguments: args }));
              conversation.push(`tool (${call.tool}): ${await this.callToolSurface(request, call.tool, args)}`);
              return;
            }
            const { accepted, problems } = await request.validateFinish(call.finish);
            if (accepted) {
              finished = call.finish;
              await emit("tool-result", "finish accepted");
            } else {
              conversation.push(`tool (finish): finish rejected: ${problems.join("; ")}`);
              await emit("tool-result", `finish rejected: ${problems.join("; ")}`);
            }
          }),
        );
        if (finished) return { finish: finished, steps: this.steps, exhausted: false };
      } else if ("tool" in step) {
        const args = step.arguments ?? {};
        this.toolCalls.push({ name: step.tool, arguments: args });
        await emit("tool-call", JSON.stringify({ tool: step.tool, arguments: args }));
        conversation.push(`tool (${step.tool}): ${await this.callToolSurface(request, step.tool, args)}`);
      } else {
        const { accepted, problems } = await request.validateFinish(step.finish);
        if (accepted) {
          await emit("tool-result", "finish accepted");
          return { finish: step.finish, steps: this.steps, exhausted: false };
        }
        const rejection = `finish rejected: ${problems.join("; ")}`;
        conversation.push(`tool (finish): ${rejection}`);
        await emit("tool-result", rejection);
      }
    }
    return { steps: this.steps, exhausted: true };
  }

  private async callToolSurface(
    request: OpenCodeRunRequest,
    name: string,
    args: Record<string, unknown>,
  ): Promise<string> {
    // The factory's tool surface (interface 3) is served as MCP (ADR-0119); OpenCode reaches it as an MCP client.
    const res = await fetch(`${request.tools.baseUrl}/mcp`, {
      method: "POST",
      headers: { authorization: `Bearer ${request.tools.token}`, "content-type": "application/json" },
      body: JSON.stringify({ jsonrpc: "2.0", id: 1, method: "tools/call", params: { name, arguments: args } }),
    });
    const body = (await res.json()) as { result?: { content?: { text?: string }[] } };
    return body.result?.content?.[0]?.text ?? "";
  }

  /** Sends the assembled prompt to the model proxy, as OpenCode does — the proxy is the only model destination. */
  private async callModelProxy(
    request: OpenCodeRunRequest,
    system: string,
    conversation: string[],
  ): Promise<void> {
    const res = await fetch(`${request.model.baseUrl}/v1/chat/completions`, {
      method: "POST",
      headers: { authorization: `Bearer ${request.model.token}`, "content-type": "application/json" },
      body: JSON.stringify({
        model: request.model.name,
        stream: true,
        messages: [{ role: "system", content: system }, { role: "user", content: conversation.join("\n") }],
      }),
    });
    await res.text();
  }
}

interface Frontmatter {
  meta: Record<string, unknown>;
  body: string;
}

/** The frontmatter/body split the materializer writes (`---\n<yaml>\n---\n<body>`). */
export function parseFrontmatter(text: string): Frontmatter {
  const m = /^---\r?\n([\s\S]*?)\r?\n---\r?\n?([\s\S]*)$/.exec(text);
  if (!m) return { meta: {}, body: text };
  const meta: Record<string, unknown> = {};
  let current: string | undefined;
  for (const line of m[1]!.split(/\r?\n/)) {
    if (!line.trim()) continue;
    const listItem = /^\s+-\s+(.*)$/.exec(line);
    const kv = /^([A-Za-z0-9_.-]+):\s*(.*)$/.exec(line);
    if (listItem && current) {
      const arr = (meta[current] as unknown[]) ?? (meta[current] = []);
      const inner = /^([A-Za-z0-9_.-]+):\s*(.*)$/.exec(listItem[1]!);
      arr.push(inner ? { [inner[1]!]: decode(inner[2]!) } : decode(listItem[1]!));
      continue;
    }
    if (kv && !/^\s/.test(line)) {
      current = kv[1]!;
      meta[current] = kv[2] === "" ? [] : decode(kv[2]!);
      continue;
    }
    const cont = /^\s{4,}([A-Za-z0-9_.-]+):\s*(.*)$/.exec(line);
    if (cont && current && Array.isArray(meta[current])) {
      const arr = meta[current] as Record<string, unknown>[];
      const last = arr[arr.length - 1];
      if (last && typeof last === "object") last[cont[1]!] = decode(cont[2]!);
    }
  }
  return { meta, body: m[2]! };
}

function decode(value: string): unknown {
  try {
    return JSON.parse(value);
  } catch {
    return value;
  }
}

function readAgent(directory: string, id: string): { body: string; meta: Record<string, unknown> } {
  const text = readFileSync(join(directory, AGENT_DIR, `${id.replace(/[^a-zA-Z0-9._-]/g, "-")}.md`), "utf8");
  return parseFrontmatter(text);
}

function readSkills(directory: string): DiscoveredSkill[] {
  const base = join(directory, SKILL_DIR);
  const entries = readdirSync(base, { withFileTypes: true }).filter((e) => e.isDirectory());
  return entries
    .map((entry) => {
      const { meta, body } = parseFrontmatter(readFileSync(join(base, entry.name, "SKILL.md"), "utf8"));
      return {
        id: typeof meta.name === "string" ? meta.name : entry.name,
        name: typeof meta.name === "string" ? meta.name : entry.name,
        description: typeof meta.description === "string" ? meta.description : undefined,
        body: body.trim(),
      };
    })
    .sort((a, b) => a.id.localeCompare(b.id));
}
