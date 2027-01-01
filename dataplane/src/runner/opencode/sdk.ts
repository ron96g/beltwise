import { mkdirSync } from "node:fs";
import { join } from "node:path";
import { fileURLToPath } from "node:url";

import { OpenCode } from "@opencode/sdk";
import { Model, Plugin, Provider } from "@opencode/plugin";

import type { Conversation, ConversationRuntime, OpenCodeRunOutcome, OpenCodeRunRequest, OpenCodeRuntime, OpenCodeSessionRequest, ToolSchema } from "./runtime.ts";
import { CONTINUE_PROMPT, FACTORY_MCP_SERVER, WRAP_UP_PROMPT } from "./runtime.ts";
import { classifyProviderError, RETRY_AFTER_TRANSIENT_MAX_MS } from "./provider-error.ts";
import { transportEnv, transportFromEnv } from "../transport.mjs";

/**
 * The real OpenCode host, extracted and reshaped from the v1 reference (`adapters/opencode/host.ts`). It runs one
 * OpenCode session in the session directory (ADR-0118 §8) with the factory's config plugin in control: the model goes
 * through the factory proxy with the run-scoped token, the only tools are the tool surface plus `finish`, and every
 * step/tool call is recorded (rule 14). It has no authority (rule 19) — no long-lived secret, no `status` write.
 *
 * The sandbox integration (bwrap) that supplies the session directory is a later slice; this adapter is the loop.
 */
export interface OpenCodeSdkOptions {
  /** OpenCode's own state (database, empty global config). A cache: the transcript is the record. */
  dataDir: string;
  /** OpenCode's warnings and errors. */
  log?: (message: string) => void;
}

type Host = Awaited<ReturnType<typeof OpenCode.create>>;

const PROVIDER_PACKAGE = "@opencode/ai/providers/openai-compatible";

/**
 * The factory's stdio MCP shim (ADR-0119 §6): it runs inside the sandbox and proxies MCP to the control-plane socket,
 * so OpenCode reaches the factory's authoritative tools (`publish_artifact`) over MCP. Resolved next to this module.
 */
export const MCP_SHIM = fileURLToPath(new URL("../mcp-shim.mjs", import.meta.url));

/** The default control-plane socket inside the sandbox (the backend bind-mounts the control socket at this path). */
const DEFAULT_SOCKET = "/run/control.sock";

/**
 * The OpenCode MCP server config for the factory's tool surface (ADR-0119 §2): a `local` stdio server that is the shim,
 * with the control socket and the run-scoped token in its environment. The socket is a sandbox fact — the backend mounts
 * the control socket at a fixed path and passes it in `FACTORY_SOCKET` — so it is not carried in the job (ADR-0119 §6).
 * The factory never sets `codemode: false`, but Code Mode is **off**: the materialized permissions deny the `execute`
 * action, so the tools are listed directly under the server's namespace (`factory_<tool>`). Enabling Code Mode is a
 * **deferred, optional optimization** (ADR-0119 §4).
 */
export function factoryMCPServer(tools: { token: string }): Record<string, unknown> {
  // A runner pod reaches the factory over the runtime listener instead of the socket (ADR-0187 §9); the shim gets the
  // same transport the runner has.
  const transport = process.env.FACTORY_RUNTIME_URL ? transportEnv(transportFromEnv()) : { FACTORY_SOCKET: process.env.FACTORY_SOCKET || DEFAULT_SOCKET };
  return {
    type: "local",
    command: [process.execPath, MCP_SHIM],
    environment: { ...transport, FACTORY_TOKEN: tools.token },
  };
}

/** Whether the run has a factory tool surface to wait for (a mounted socket or a runtime URL). */
function hasFactoryTools(): boolean {
  return Boolean(process.env.FACTORY_SOCKET || process.env.FACTORY_RUNTIME_URL);
}

/**
 * The factory's deny-all baseline, passed as inline config `content` (ADR-0118 §7). Inline content loads **above**
 * project config, so the workspace's own `.opencode/opencode.json` cannot widen the agent's permissions; the
 * materialized agent's frontmatter (appended after this baseline) is the only source of allows.
 */
const DENY_ALL_PERMISSION = { action: "*", resource: "*", effect: "deny" } as const;

/**
 * OpenCode activates its plugins asynchronously after a Location boots; wait for the run's agent to appear. Generous on
 * purpose: under gVisor on a busy node boot alone measured >40 s, and a too-tight bound failed healthy runs.
 */
const AGENT_READY_TIMEOUT_MS = 120_000;
const AGENT_READY_POLL_MS = 100;
/** OpenCode discovers an MCP server's tools shortly after the server connects; bound the wait for them to register. */
const MCP_TOOLS_TIMEOUT_MS = 15_000;
/** A soft bound: without the factory's MCP server the run proceeds (no factory tool surface), so never wait long. */
const MCP_READY_TIMEOUT_MS = 15_000;

/** A provider blip (a 5xx, or a short rate limit) is retried in the pod at most this many times before the run fails
 *  (ADR-0201). The run keeps its context across the retries. */
const MAX_TRANSIENT_ATTEMPTS = 3;
/** The shortest wait between in-pod retries, when the provider gave no (or a shorter) Retry-After. */
const RETRY_BACKOFF_MS = 2_000;

/** One run's mutable state, keyed by its OpenCode session id (a sub-agent resolves to its parent's run). */
interface RunState {
  /** A run's request carries `finish`; a discussion's has none (ADR-0191 §1). */
  readonly request: OpenCodeSessionRequest & { finish?: ToolSchema };
  steps: number;
  finish?: unknown;
  error?: { message: string; failureClass?: "infrastructure" | "agent" };
  done: boolean;
  seq: number;
  record(role: string, content: string): void;
}

export function createOpenCodeRuntime(options: OpenCodeSdkOptions): OpenCodeRuntime & ConversationRuntime {
  return new SdkRuntime(options);
}

class SdkRuntime implements OpenCodeRuntime, ConversationRuntime {
  private instance?: Promise<Host>;
  private readonly runs = new Map<string, RunState>();
  private readonly options: OpenCodeSdkOptions;
  /** Per-directory readers of OpenCode's tool registry, captured from the plugin context at activation. */
  private readonly toolLists = new Map<string, () => Promise<readonly { id?: string; name?: string }[]>>();

  constructor(options: OpenCodeSdkOptions) {
    this.options = options;
  }

  async close(): Promise<void> {
    const instance = this.instance;
    this.instance = undefined;
    if (instance) await (await instance).close().catch(() => {});
  }

  async run(request: OpenCodeRunRequest): Promise<OpenCodeRunOutcome> {
    const oc = await this.ensure();
    const providerID = this.register(request);

    // The factory plugin's transforms (which register the proxy provider and the `finish` tool for this run) run once,
    // when OpenCode activates its plugins. Register the run *before* activation so those transforms see it, keyed by
    // directory for now and re-keyed to the session id once the session exists.
    let seq = 0;
    const st: RunState = {
      request,
      steps: 0,
      done: false,
      seq: 0,
      record: (role, content) => {
        const event = { seq: ++seq, role, content };
        void request.report(event).catch(() => {});
      },
    };
    const provisional = `pending:${request.directory}`;
    this.runs.set(provisional, st);

    // OpenCode boots the Location and activates its plugins (the factory plugin, the config plugins that discover the
    // materialized agent/skills) asynchronously. Wait for the run's agent to be discovered before starting the session
    // so we never race activation and select an agent that does not exist yet (ADR-0118 §1).
    let sessionID: string;
    try {
      await this.waitForAgent(oc, request);
      // The factory's MCP tools are reached over the control socket the sandbox mounts (FACTORY_SOCKET). Wait for the
      // server to connect and its tools to register before starting the session, so the model is offered them
      // (ADR-0119 §2/§6). Without a socket there is no factory tool surface to wait for.
      if (hasFactoryTools()) {
        await this.waitForMCP(oc, request);
        await this.waitForMCPTools(request);
      }
      const session = await oc.sessions.create({
        location: { directory: request.directory },
        agent: request.agent,
        model: { providerID, id: request.model.name },
        title: "factory agent run",
      });
      sessionID = session.id;
      this.runs.delete(provisional);
      this.runs.set(sessionID, st);
    } catch (e) {
      this.runs.delete(provisional);
      throw e;
    }
    st.seq = seq;
    st.record("note", `OpenCode session ${sessionID} in ${request.directory}`);

    try {
      await oc.sessions.prompt({ sessionID, text: request.prompt });
      // The run's loop ends deterministically: it stops at the step budget, giving the agent **one** final wrap-up turn
      // that asks it to call `finish` (tools remain available so `finish` can be called). If the agent still does not
      // finish, the run ends as a clear failure — it never runs past its budget (ADR-0118 §2).
      let wrapped = false;
      for (;;) {
        await oc.sessions.wait({ sessionID }).catch(() => {});
        if (st.done || st.finish || st.error) break;
        if (st.steps >= request.maxSteps) {
          if (wrapped) break;
          wrapped = true;
          st.record("user", WRAP_UP_PROMPT);
          await oc.sessions.prompt({ sessionID, text: WRAP_UP_PROMPT });
          continue;
        }
        st.record("user", CONTINUE_PROMPT);
        await oc.sessions.prompt({ sessionID, text: CONTINUE_PROMPT });
      }
    } finally {
      await oc.sessions.remove({ sessionID }).catch(() => {});
      this.runs.delete(sessionID);
    }

    return {
      finish: st.finish,
      steps: st.steps,
      exhausted: !st.finish && !st.error,
      error: st.error,
    };
  }

  private ensure(): Promise<Host> {
    this.instance ??= this.start().catch((e) => {
      this.instance = undefined;
      throw e;
    });
    return this.instance;
  }

  /** Wait (bounded) for OpenCode to discover the run's agent, which proves its plugins have activated. */
  private async waitForAgent(oc: Host, request: OpenCodeRunRequest): Promise<void> {
    const deadline = Date.now() + AGENT_READY_TIMEOUT_MS;
    for (;;) {
      try {
        await oc.agent.get({ agentID: request.agent, location: { directory: request.directory } });
        return;
      } catch (e) {
        if (Date.now() >= deadline) {
          throw new Error(`OpenCode did not discover agent "${request.agent}" in ${request.directory}: ${String(e)}`);
        }
        await new Promise((resolve) => setTimeout(resolve, AGENT_READY_POLL_MS));
      }
    }
  }

  /** Wait (bounded) for the factory's MCP server to connect (ADR-0119 §6). */
  private async waitForMCP(oc: Host, request: OpenCodeRunRequest): Promise<void> {
    const deadline = Date.now() + MCP_READY_TIMEOUT_MS;
    for (;;) {
      try {
        const list = await oc.mcp.list({ location: { directory: request.directory } });
        const server = list.data.find((s: { name: string; status: { status: string } }) => s.name === FACTORY_MCP_SERVER);
        if (server?.status.status === "connected") return;
      } catch {
        /* not ready yet */
      }
      if (Date.now() >= deadline) return;
      await new Promise((resolve) => setTimeout(resolve, AGENT_READY_POLL_MS));
    }
  }

  /**
   * Wait (bounded) for OpenCode to register the factory MCP server's tools in its tool registry. OpenCode discovers an
   * MCP server's tools asynchronously after the server connects, so a session started too early would not offer them to
   * the model (ADR-0119 §2). The registry is read through the plugin context captured at activation.
   */
  private async waitForMCPTools(request: OpenCodeRunRequest): Promise<void> {
    const list = this.toolLists.get(request.directory);
    if (!list) return;
    const deadline = Date.now() + MCP_TOOLS_TIMEOUT_MS;
    for (;;) {
      try {
        const tools = await list();
        if (tools.some((t) => (t.id ?? t.name ?? "").startsWith(`${FACTORY_MCP_SERVER}_`))) return;
      } catch {
        /* not ready yet */
      }
      if (Date.now() >= deadline) return;
      await new Promise((resolve) => setTimeout(resolve, AGENT_READY_POLL_MS));
    }
  }

  private async start(): Promise<Host> {
    const config = join(this.options.dataDir, "config");
    mkdirSync(config, { recursive: true });
    return OpenCode.create({
      log: this.options.log ? { level: "warn", emit: (entry: { level: string; message: string }) => this.options.log!(`[opencode] ${entry.level}: ${entry.message}`) } : undefined,
      plugins: [this.plugin()],
      // Project discovery is on so OpenCode finds the factory's `.opencode/agents` and `.opencode/skills` and loads
      // `AGENTS.md` in the session directory (ADR-0118 §1/§5). The workspace's own `.opencode` is never trusted: the
      // inline `content` baseline loads above project config and denies every action, so only the materialized agent's
      // frontmatter (its per-run permissions) grants anything (ADR-0118 §7). The factory plugin runs before OpenCode's
      // config-agent plugin creates the agent, so it cannot re-enforce the agent here; the per-run model is pinned on
      // the session and the per-run permissions are the materialized frontmatter.
      config: {
        claude: false,
        directory: config,
        content: JSON.stringify({ permissions: [DENY_ALL_PERMISSION] }),
      },
      database: { path: join(this.options.dataDir, "opencode.db") },
      fs: { filewatcher: false },
      models: { fetch: false },
    });
  }

  /** The factory's config plugin: it decides the model, the tools and the finish contract (rule 4/7/17/19). */
  private plugin(): Plugin.Plugin {
    const runtime = this;
    return Plugin.define({
      id: "software-factory",
      async setup(ctx) {
        const st = () => runtime.runFor(ctx.location.directory);
        // Capture a reader of OpenCode's tool registry so a run can wait until the factory's MCP tools are registered
        // (they are discovered asynchronously after the server connects; ADR-0119 §2).
        runtime.toolLists.set(ctx.location.directory, () => ctx.tool.list());
        await ctx.provider.transform((editor) => {
          const current = st();
          if (!current) return;
          const pid = Provider.ID.make("factory");
          editor.add({
            info: {
              ...Provider.Info.empty(pid),
              name: "factory",
              activation: "enabled",
              package: PROVIDER_PACKAGE,
              // The proxy serves the OpenAI-shaped `/chat/completions` the package posts to; `apiKey` is the run-scoped
              // token (rule 16/17), never a provider secret.
              settings: { baseURL: current.request.model.baseUrl, apiKey: current.request.model.token },
            } as never,
            models: [Model.Info.default(pid, Model.ID.make(current.request.model.name)) as never],
          });
        });
        // The factory's own tool surface is presented automatically to every run (ADR-0119 §2): it is registered as the
        // `factory` MCP server, reached through the stdio shim over the control socket. The factory never sets
        // `codemode: false`; Code Mode is off because the permissions deny `execute` (a deferred optional optimization,
        // ADR-0119 §4).
        await ctx.mcp.transform((editor) => {
          const current = st();
          if (!current) return;
          editor.set("factory", factoryMCPServer(current.request.tools) as never);
        });
        // The transform edits the config; MCP servers are connected on reload, so the factory's tools become available
        // to the model (ADR-0119 §2).
        await ctx.mcp.reload();
        await ctx.tool.transform((editor) => {
          const current = st();
          if (!current) return;
          const schemas: ToolSchema[] = current.request.finish ? [current.request.finish] : [];
          for (const schema of schemas) {
            editor.add({
              name: schema.name,
              description: schema.description,
              input: schema.parameters as never,
              execute: async (input: unknown) => ({ content: await runtime.invoke(current, (input ?? {}) as Record<string, unknown>) }) as never,
            });
          }
        });
        await ctx.session.hook("context", (ev) => {
          const current = runtime.runs.get(ev.sessionID);
          if (!current) return;
          current.steps++;
          current.record("note", `model step ${current.steps} (${current.request.model.name})`);
        });
        // A failed model call ends the run deterministically (ADR-0125): the proxy is the authority on model access, so
        // A provider failure is a run outcome, never a step-budget burn (ADR-0125). A **transient** blip (a 5xx, or a
        // short rate limit) is retried in the pod a bounded number of times (ADR-0201) — the run keeps its context; a
        // **terminal** failure (auth/payment, or a quota/credits 429 with a long Retry-After), or a blip that persists
        // past the bound, ends the run at once with the provider's own message, so the item stops visibly. The
        // provider's status and message travel in the proxy's 502 body (ADR-0125).
        await ctx.session.hook("retry", (ev) => {
          const current = runtime.runs.get(ev.sessionID);
          if (!current || current.done || current.error) return;
          const failure = classifyProviderError(ev.error);
          if (failure.transient && ev.attempt <= MAX_TRANSIENT_ATTEMPTS) {
            const delay = Math.min(Math.max(failure.retryAfterMs ?? 0, RETRY_BACKOFF_MS), RETRY_AFTER_TRANSIENT_MAX_MS);
            current.record("note", `model call failed transiently (attempt ${ev.attempt}/${MAX_TRANSIENT_ATTEMPTS}); retrying in ${delay}ms: ${failure.message}`);
            ev.decision = { retry: true, delay };
            return;
          }
          current.record("note", `model call failed: ${failure.message}`);
          current.error = { message: failure.message, failureClass: failure.failureClass };
          ev.decision = { retry: false };
        });
        await ctx.tool.hook("execute.before", (ev) => {
          const current = runtime.runs.get(ev.sessionID);
          if (!current) return;
          current.record("tool-call", JSON.stringify({ tool: ev.tool, arguments: ev.input ?? {} }));
        });
        await ctx.tool.hook("execute.after", (ev) => {
          const current = runtime.runs.get(ev.sessionID);
          if (!current) return;
          // "ok" is transport-level: the factory's own answer is in the observed record (ADR-0176 §4).
          current.record("tool-result", ev.status === "completed" ? "ok" : `error: ${ev.error.message}`);
        });
      },
    });
  }

  private runFor(directory: string): RunState | undefined {
    return [...this.runs.values()].find((r) => r.request.directory === directory);
  }

  /** `finish` is the factory's tool: it validates the contract and either accepts or returns the corrections. */
  /**
   * Open a long-lived session that answers turns (ADR-0191 §1): the same factory plugin (proxy provider, MCP tool
   * surface, recorded tool calls) without `finish`. The answer's text streams from OpenCode's `session.text.*` events.
   */
  async converse(request: OpenCodeSessionRequest): Promise<Conversation> {
    const oc = await this.ensure();
    const providerID = this.register(request as OpenCodeRunRequest);
    let seq = 0;
    const st: RunState = {
      request,
      steps: 0,
      done: false,
      seq: 0,
      record: (role, content) => {
        void request.report({ seq: ++seq, role, content }).catch(() => {});
      },
    };
    const provisional = `pending:${request.directory}`;
    this.runs.set(provisional, st);
    let sessionID: string;
    try {
      await this.waitForAgent(oc, request as OpenCodeRunRequest);
      if (hasFactoryTools()) {
        await this.waitForMCP(oc, request as OpenCodeRunRequest);
        await this.waitForMCPTools(request as OpenCodeRunRequest);
      }
      const session = await oc.sessions.create({
        location: { directory: request.directory },
        agent: request.agent,
        model: { providerID, id: request.model.name },
        title: "factory discussion",
      });
      sessionID = session.id;
      this.runs.delete(provisional);
      this.runs.set(sessionID, st);
    } catch (e) {
      this.runs.delete(provisional);
      throw e;
    }

    // The answer's text: deltas stream to the current turn; each ended text part is kept as the turn's answer.
    const abort = new AbortController();
    let onDelta: ((delta: string) => void) | undefined;
    let ended: string[] = [];
    const events = (oc as unknown as { events: { subscribe(o: { types: string[]; signal: AbortSignal }): AsyncIterable<{ type: string; data?: { sessionID?: string; delta?: string; text?: string } }> } }).events;
    const subscribed = (async () => {
      try {
        for await (const ev of events.subscribe({ types: ["session.text.delta", "session.text.ended"], signal: abort.signal })) {
          if (ev.data?.sessionID !== sessionID) continue;
          if (ev.type === "session.text.delta" && ev.data.delta) onDelta?.(ev.data.delta);
          if (ev.type === "session.text.ended" && typeof ev.data.text === "string") ended.push(ev.data.text);
        }
      } catch {
        /* closed */
      }
    })();

    return {
      turn: async (text, onText) => {
        st.error = undefined;
        ended = [];
        let streamed = "";
        onDelta = (delta) => {
          streamed += delta;
          onText(delta);
        };
        try {
          await oc.sessions.prompt({ sessionID, text });
          await oc.sessions.wait({ sessionID }).catch(() => {});
          // Text events are delivered asynchronously; give the last ones a moment to arrive.
          await new Promise((resolve) => setTimeout(resolve, 50));
        } finally {
          onDelta = undefined;
        }
        const failure = st.error as RunState["error"];
        if (failure) throw new Error(failure.message);
        const answer = ended.filter((t) => t.trim()).join("\n\n");
        return answer || streamed;
      },
      close: async () => {
        abort.abort();
        await subscribed;
        await oc.sessions.remove({ sessionID }).catch(() => {});
        this.runs.delete(sessionID);
      },
    };
  }

  private async invoke(st: RunState, args: Record<string, unknown>): Promise<string> {
    const { accepted, problems } = await (st.request as OpenCodeRunRequest).validateFinish(args);
    if (accepted) {
      st.finish = args;
      st.done = true;
      return "Result accepted. The run is complete: stop now.";
    }
    return `finish rejected. Fix these problems and call finish again:\n- ${problems.join("\n- ")}`;
  }

  private register(request: OpenCodeRunRequest): string {
    // The provider is registered by the plugin from the run's request; the id is stable for the proxy endpoint.
    return "factory";
  }
}
