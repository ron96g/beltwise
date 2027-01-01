// The Explainer adapter (ADR-0144 §2): runs in the Next server's chat loop. It records the question as an Explanation
// on the control plane (UI listener), answers through the factory's model proxy with the agent's persona + the explain
// contract and read-only tools only, streams the text, and writes the answer back once. No sandbox, no AgentRun, no
// write tool exists on this path.

import { jsonSchema, stepCountIs, streamText, tool, type ToolSet } from "ai";

import type { ItemDetail, Transcript } from "../api";
import { uiApiBase } from "../chat-session";
import { buildChatModel, chatModelConfig } from "../model";
import { artifactText, bounded } from "../rivet/read-tools";
import type { ExplainRequest, ExplainStream, Explainer } from "./port";
import { explainContext, explainSystem, resolveRun } from "./prompt";

interface ExplainSession {
  name: string;
  run: string;
  agent: string;
  prompt?: string;
  tier: string;
  token: string;
  model: string;
  proxyBaseUrl: string;
  thread?: { question: string; answer: string }[];
}

async function authHeaders(): Promise<Record<string, string>> {
  try {
    const { serverAuthHeaders } = await import("../server/auth");
    return await serverAuthHeaders();
  } catch {
    return {};
  }
}

async function getJSON<T>(base: string, path: string): Promise<T> {
  const res = await fetch(`${base}${path}`, { cache: "no-store", headers: await authHeaders() });
  if (!res.ok) throw new Error(`GET ${path} -> ${res.status}`);
  return (await res.json()) as T;
}

async function postJSON<T>(base: string, path: string, body: unknown): Promise<T> {
  const res = await fetch(`${base}${path}`, { method: "POST", headers: { "content-type": "application/json", ...(await authHeaders()) }, body: JSON.stringify(body), cache: "no-store" });
  const text = (await res.text()).trim();
  if (!res.ok) throw new ExplainError(res.status, text || `POST ${path} -> ${res.status}`);
  return JSON.parse(text) as T;
}

/** ExplainError carries the UI API's status so the route answers 400/404 as such. */
export class ExplainError extends Error {
  constructor(
    readonly status: number,
    message: string,
  ) {
    super(message);
  }
}

/** explainTools is the complete tool set of an explanation: three reads, no writes. */
export function explainTools(base: string, detail: ItemDetail, run: string): ToolSet {
  const enc = encodeURIComponent;
  return {
    get_artifact: tool({
      description: "Read one of the item's artifacts (by name) as Markdown.",
      inputSchema: jsonSchema<{ name: string }>({ type: "object", properties: { name: { type: "string" } }, required: ["name"], additionalProperties: false }),
      execute: async ({ name }) => {
        const a = (detail.artifacts ?? []).find((x) => x.name === name);
        return a ? bounded({ name: a.name, type: a.type, markdown: artifactText(a) }) : { error: `no artifact ${name}` };
      },
    }),
    get_run_input: tool({
      description: "Read one of your run's inputs (by artifact type) as Markdown.",
      inputSchema: jsonSchema<{ type: string }>({ type: "object", properties: { type: { type: "string" } }, required: ["type"], additionalProperties: false }),
      execute: async ({ type }) => {
        const a = [...(detail.artifacts ?? [])].reverse().find((x) => x.type === type);
        return a ? bounded({ name: a.name, type: a.type, markdown: artifactText(a) }) : { error: `no input of type ${type}` };
      },
    }),
    get_transcript_page: tool({
      description: "Read a page of your run's observed record (the factory's record of your model and tool calls).",
      inputSchema: jsonSchema<{ offset?: number; limit?: number }>({
        type: "object",
        properties: { offset: { type: "integer" }, limit: { type: "integer" } },
        additionalProperties: false,
      }),
      execute: async ({ offset = 0, limit = 20 }) => {
        const t = await getJSON<Transcript>(base, `/api/v1/transcripts/${enc(run)}`);
        const all = t.observed ?? [];
        return bounded({ total: all.length, offset, entries: all.slice(offset, offset + Math.min(limit, 50)) });
      },
    }),
  };
}

/** HTTPExplainer is the adapter over the control plane's UI API and the model proxy. */
export class HTTPExplainer implements Explainer {
  constructor(private readonly base: string = uiApiBase()) {}

  async explain(req: ExplainRequest): Promise<ExplainStream> {
    const enc = encodeURIComponent;
    const detail = await getJSON<ItemDetail>(this.base, `/api/v1/workitems/${enc(req.workItem)}`).catch(() => {
      throw new ExplainError(404, `no work item ${req.workItem}`);
    });
    const run = resolveRun(detail, req);
    if (!run) throw new ExplainError(400, "no run to ask: name a run, a stage/step or an artifact of the item");
    const session = await postJSON<ExplainSession>(this.base, "/api/v1/explanations", {
      workItem: req.workItem,
      run: run.name,
      question: req.question,
      quote: req.quote,
      via: req.via,
      thread: req.thread,
    });
    const transcript = await getJSON<Transcript>(this.base, `/api/v1/transcripts/${enc(run.name)}`).catch(() => ({ run: run.name, observed: [], reported: [] }));
    const model = buildChatModel(chatModelConfig(process.env, session), session.token);
    const result = streamText({
      model,
      system: explainSystem(session.prompt, session.agent),
      messages: [{ role: "user", content: explainContext({ detail, run, observed: transcript.observed ?? [], question: req.question, quote: req.quote, thread: session.thread }) }],
      tools: explainTools(this.base, detail, run.name),
      stopWhen: stepCountIs(4),
    });
    const record = (body: unknown) => postJSON(this.base, `/api/v1/explanations/${enc(session.name)}/answer`, body).catch(() => undefined);
    const done = (async () => {
      try {
        const text = (await result.text).trim();
        await record({ answer: text || "(no answer)", model: session.model });
        return text;
      } catch (e) {
        const message = e instanceof Error ? e.message : String(e);
        await record({ error: message, model: session.model });
        throw e;
      }
    })();
    done.catch(() => undefined);
    return { explanation: session.name, run: run.name, agent: session.agent, text: result.textStream, done };
  }
}
