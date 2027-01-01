import type { Output, RuntimeEvent } from "../../session/port.ts";

/**
 * The narrow seam the host depends on to drive one OpenCode session (ADR-0118). Two implementations: the real
 * `@opencode/sdk` host (`sdk.ts`) and a test double (`../../testing/fake-opencode.ts`). Keeping it small means the
 * host's behaviour — materialization, the prompt, the finish contract, event recording — is testable without OpenCode.
 */

/** A tool schema the model is offered, as JSON Schema. */
export interface ToolSchema {
  name: string;
  description: string;
  parameters: Record<string, unknown>;
}

/**
 * The name of the factory's MCP tool server, presented automatically to every run (ADR-0119 §2). OpenCode namespaces
 * an MCP server's tools as `<server>_<tool>` (e.g. `factory_publish_artifact`), and its permission action is that
 * effective name — so the materialized agent must allow it (ADR-0118 §7).
 */
export const FACTORY_MCP_SERVER = "factory";

/**
 * The prompts the host uses to drive a run to its end (ADR-0118 §2). They restate the one completion protocol: publish
 * each declared output with `publish_artifact`, then call `finish` exactly once with a summary (and the outcome when the
 * step declares one). Exported so the real runtime and the test double share exactly the same words.
 */

/** Sent when an agent ended a turn without finishing: continue the work, or finish. */
export const CONTINUE_PROMPT =
  "Continue using the tools. When every declared output is published with `publish_artifact` and the work is done, call `finish` exactly once with a summary.";

/** Sent once the step budget is reached: stop exploring and finish now (the run's final turn). */
export const WRAP_UP_PROMPT =
  "You have reached your step budget. Stop exploring now and call `finish` with a summary of what you accomplished" +
  " (and your outcome, if the task asked for one). Do not start new work.";

/** What one OpenCode session needs, for a run or a discussion (ADR-0191 §1). */
export interface OpenCodeSessionRequest {
  /** The session directory OpenCode starts in; it holds the materialized `.opencode/` config and inputs. */
  directory: string;
  /** The OpenCode agent id to select (discovered from `.opencode/agents/<id>.md`). */
  agent: string;
  /** The model proxy and the run-scoped token the run authenticates with (rule 16/17). */
  model: { baseUrl: string; name: string; token: string };
  /** The factory's scoped tool surface (interface 3), served as MCP (ADR-0119). */
  tools: {
    /** A direct MCP endpoint base (tests / non-sandbox callers). */
    baseUrl: string;
    token: string;
    names: string[];
  };
  /** Record every model step, tool call and assistant message (rule 14). */
  report(event: RuntimeEvent): Promise<void>;
}

export interface OpenCodeRunRequest extends OpenCodeSessionRequest {
  /** The user prompt: the task plus the input index. Never a skill body or an input's content. */
  prompt: string;
  /** The `finish` tool the factory offers (built by the host from the run's declared outputs). */
  finish: ToolSchema;
  /** The run's step budget. */
  maxSteps: number;
  /** The `finish` contract: validate a raw payload; return the problems to correct, or accept it. */
  validateFinish(args: Record<string, unknown>): Promise<{ accepted: boolean; problems: string[] }>;
}

export interface OpenCodeRunOutcome {
  /** The accepted raw `finish` payload, if the run finished (untrusted). */
  finish?: unknown;
  /** Model steps taken. */
  steps: number;
  /** The step budget ran out without an accepted `finish`. */
  exhausted: boolean;
  /** A model/provider failure that ended the run, after any bounded transient retries (ADR-0201). */
  error?: { message: string; failureClass?: "infrastructure" | "agent" };
}

export interface OpenCodeRuntime {
  run(request: OpenCodeRunRequest): Promise<OpenCodeRunOutcome>;
  /** Release the host's resources. Idempotent. */
  close?(): Promise<void>;
}

/**
 * A long-lived OpenCode session that answers turns (ADR-0191 §1): the discussion host's seam. There is no `finish`:
 * each turn ends when the agent stops, and the session lives until it is closed.
 */
export interface Conversation {
  /** Send one turn; `onText` receives the answer's deltas as they stream. Resolves to the full answer. */
  turn(text: string, onText: (delta: string) => void): Promise<string>;
  close(): Promise<void>;
}

export interface ConversationRuntime {
  converse(request: OpenCodeSessionRequest): Promise<Conversation>;
  /** Release the host's resources. Idempotent. */
  close?(): Promise<void>;
}
