// The chat route (ADR-0107 §2, ADR-0142). It runs Rivet's chat loop with the Vercel AI SDK and streams the reply. The
// model is reached only through the factory's model proxy, with a scoped chat token the control plane issues — the UI
// never holds a provider key (rule 17) and the proxy stays the authoritative, recorded model path (rule 14): every
// tool call and tool result travels in the model messages the proxy records.
//
// Rivet's persona is `Agent/rivet` (resolved by the chat session); every turn carries the page context. Server tools
// read the UI API (bounded) and ask agents; the client's tools navigate (frontend) or are action confirm cards (human),
// which only the person's Confirm executes (ADR-0142 §4).

import { convertToModelMessages, jsonSchema, stepCountIs, streamText, tool, createUIMessageStream, createUIMessageStreamResponse, type ToolSet, type UIMessage } from "ai";

import { HTTPExplainer } from "../../../lib/explain/explainer";
import type { Explainer } from "../../../lib/explain/port";
import { createChatSession, uiApiBase } from "../../../lib/chat-session";
import { buildChatModel, chatModelConfig } from "../../../lib/model";
import { contextNote, sanitizePageContext, withPageViewer, type PageContext } from "../../../lib/rivet/context";
import { currentSession, mappedPrincipal } from "../../../lib/server/auth";
import { readTools, runReadTool } from "../../../lib/rivet/read-tools";
import { anchorNotes, type ProposedNote } from "../../../lib/rivet/feedback";
import type { ItemDetail } from "../../../lib/api";

// The chat route needs Node APIs (the control-plane fetch and the proxy call), not the edge runtime.
export const runtime = "nodejs";

// The fallback persona when `Agent/rivet` is not applied; the CR's body is the real prompt (ADR-0142 §1).
const SYSTEM_PROMPT = [
  "You are Rivet, the in-site assistant for the Software Factory console. Always use the page context; read with tools before answering; never claim you cannot see the page.",
  "You help a person understand work items, their evidence and their transcripts, and you can ask an item's agents a question.",
  "Use the page tools to navigate and read the site instead of guessing. Use ask_agent to ask an agent involved in a work item's workflow a question.",
  "Every change is an action tool the human confirms; you never decide a gate yourself.",
].join(" ");

/** The request body assistant-ui's AssistantChatTransport sends. */
interface ChatRequestBody {
  messages: UIMessage[];
  /** The client's tools (navigation and action cards) as JSON Schemas, sent by AssistantChatTransport. */
  tools?: Record<string, { description?: string; parameters?: unknown }>;
  pageContext?: unknown;
}

/** The largest chat request body the route reads before parsing it: a bound on an unauthenticated surface. */
const MAX_BODY_BYTES = 1 << 20; // 1 MiB

/**
 * POST runs one chat turn: it obtains a scoped chat token, builds the OpenAI-compatible client against the factory
 * proxy, and streams the model's reply. Tools are wired per turn (the page/frontend tools and ask_agent).
 */
export async function POST(req: Request): Promise<Response> {
  const declared = Number(req.headers.get("content-length") ?? "0");
  if (declared > MAX_BODY_BYTES) {
    return new Response("payload too large", { status: 413 });
  }
  const raw = await req.text();
  if (raw.length > MAX_BODY_BYTES) {
    return new Response("payload too large", { status: 413 });
  }
  let body: ChatRequestBody;
  try {
    body = JSON.parse(raw) as ChatRequestBody;
  } catch {
    return new Response("bad request", { status: 400 });
  }
  // The signed-in identity comes from the server-side session, never from the client page context (ADR-0222); the
  // control plane supplies the mapped internal roles (ADR-0223) — raw IdP groups are shown for display only.
  const consoleSession = await currentSession();
  const sessionPrincipal = consoleSession?.principal;
  const mapped = consoleSession ? await mappedPrincipal(consoleSession.idToken) : undefined;
  const viewer = sessionPrincipal
    ? { ...sessionPrincipal, groups: mapped?.groups ?? sessionPrincipal.groups, roles: mapped?.roles ?? [] }
    : undefined;
  const ctx = withPageViewer(sanitizePageContext(body.pageContext), viewer);

  // The client sends a stable per-session name, so the control plane reuses one scoped token across turns (rule 14).
  const chatName = req.headers.get("x-chat-session")?.slice(0, 64) ?? "";
  let session;
  try {
    session = await createChatSession(undefined, chatName);
  } catch (e) {
    return errorStream(`Rivet could not start a chat session with the control plane (${uiApiBase()}): ${message(e)}`);
  }
  const model = buildChatModel(chatModelConfig(process.env, session), session.token);

  const result = streamText({
    model,
    system: `${session.prompt || SYSTEM_PROMPT}\n\n${contextNote(ctx)}`,
    messages: await convertToModelMessages(body.messages),
    tools: { ...clientTools(body.tools), ...chatTools(ctx) },
    stopWhen: stepCountIs(8),
  });

  return result.toUIMessageStreamResponse({ onError: (e) => explainError(e, session.model) });
}

function message(e: unknown): string {
  return e instanceof Error ? e.message : String(e);
}

/** explainError turns a failed turn into the real reason the person can act on (ADR-0142 §6). */
export function explainError(e: unknown, model = ""): string {
  const err = e as { statusCode?: number; responseBody?: string; cause?: { code?: string } };
  const text = message(e);
  if (err?.cause?.code === "ECONNREFUSED" || /ECONNREFUSED|fetch failed/.test(text)) {
    return "The factory's model proxy is unreachable (is the control plane running with its services address?): " + text;
  }
  if (err?.statusCode) {
    const detail = (err.responseBody ?? "").trim().slice(0, 300) || text;
    if (err.statusCode === 404 || /model|tier/i.test(detail)) {
      return `The model proxy refused ${model || "the model"} (${err.statusCode}): ${detail}. Check the ModelProvider's tier mapping.`;
    }
    return `The model proxy answered ${err.statusCode}: ${detail}`;
  }
  return text || "The chat failed without a reason.";
}

/** errorStream answers a turn that could not start with its reason, as a chat error the thread shows. */
function errorStream(errorText: string): Response {
  return createUIMessageStreamResponse({
    stream: createUIMessageStream({ execute: ({ writer }) => writer.write({ type: "error", errorText }) }),
  });
}

/** clientTools declares the browser's tools to the model (executed or confirmed in the browser, never here). */
export function clientTools(tools: ChatRequestBody["tools"]): ToolSet {
  const out: ToolSet = {};
  for (const [name, t] of Object.entries(tools ?? {})) {
    out[name] = tool({ description: t.description, inputSchema: jsonSchema((t.parameters ?? { type: "object" }) as never) });
  }
  return out;
}

/**
 * chatTools is the server-side tool set the model may call. The page/frontend tools are registered on the client and
 * executed there (assistant-ui frontend tools, ADR-0107 §3); ask_agent is a server tool that creates a durable,
 * recorded run and returns its answer (ADR-0107 §4). It has no gate authority: it can ask, never approve or decide.
 */
export function chatTools(ctx: PageContext = {}, explainer: Explainer = new HTTPExplainer()): ToolSet {
  const get = async (path: string) => {
    let headers: Record<string, string> = {};
    try {
      const { serverAuthHeaders } = await import("../../../lib/server/auth");
      headers = await serverAuthHeaders();
    } catch {
      // outside a request (unit tests): no session
    }
    const res = await fetch(`${uiApiBase()}${path}`, { cache: "no-store", headers });
    if (!res.ok) throw new Error(`GET ${path} -> ${res.status}: ${(await res.text()).trim().slice(0, 200)}`);
    return res.json();
  };
  const reads: ToolSet = {};
  for (const t of readTools()) {
    reads[t.name] = tool({
      description: t.description,
      inputSchema: jsonSchema<Record<string, unknown>>(t.inputSchema as never),
      execute: (input) => runReadTool(t.name, input, { get }),
    });
  }
  return {
    ...reads,
    // ADR-0148: anchored feedback — validated here (live artifact, verbatim quote) before the card is shown; a note that
    // does not anchor comes back as a repair error. The card (FeedbackProposal) creates the drafts on the human's click.
    propose_feedback: tool({
      description:
        "Propose feedback notes for the human to approve in one card. Each note is on a live artifact of the item (its name from get_item/get_artifact), with a quote copied verbatim from that artifact and the change you suggest as the comment. Nothing is created until the human clicks.",
      inputSchema: jsonSchema<{ item?: string; notes: ProposedNote[] }>({
        type: "object",
        properties: {
          item: { type: "string", description: "The work item (default: the active item)." },
          notes: {
            type: "array",
            minItems: 1,
            maxItems: 10,
            items: {
              type: "object",
              properties: {
                artifact: { type: "string", description: "The artifact's name." },
                quote: { type: "string", description: "A passage copied verbatim from the artifact." },
                comment: { type: "string", description: "What the agent should change." },
              },
              required: ["artifact", "quote", "comment"],
              additionalProperties: false,
            },
          },
        },
        required: ["notes"],
        additionalProperties: false,
      }),
      execute: async ({ item, notes }) => {
        const name = item || ctx.item;
        if (!name) return { error: "no work item: open one or name it" };
        const detail = (await get(`/api/v1/workitems/${encodeURIComponent(name)}`)) as ItemDetail;
        const anchored = anchorNotes(detail, notes);
        if ("problems" in anchored) return { accepted: false, problems: anchored.problems };
        return { accepted: true, item: name, notes: anchored.notes, status: "shown to the human as a proposal card; nothing is created until they click" };
      },
    }),
    get_page_context: tool({
      description: "Where the person is: the route, the active work item, the selected phase/stage/run, any selected text and the signed-in user (server-derived; absent in loopback mode).",
      inputSchema: jsonSchema<Record<string, never>>({ type: "object", properties: {}, additionalProperties: false }),
      execute: async () => ctx,
    }),
    // ADR-0144 §4: ask the agent that did a run — a fast, read-only explanation (no AgentRun), recorded as an
    // Explanation; the target defaults to the page context (the open item and its selected run).
    ask_agent: tool({
      description:
        "Ask the agent that did a run a question about its work (read-only, fast). Name a run, or a stage/step or an artifact (the newest live run); defaults to the run selected on the page. You may ask several agents in one turn.",
      inputSchema: jsonSchema<{ workItem?: string; run?: string; stage?: string; step?: string; artifact?: string; question: string; quote?: string; thread?: string }>({
        type: "object",
        properties: {
          workItem: { type: "string", description: "The work item (default: the active item)." },
          run: { type: "string", description: "The run to ask about." },
          stage: { type: "string", description: "Or: the stage whose newest run to ask." },
          step: { type: "string", description: "Optional step of that stage." },
          artifact: { type: "string", description: "Or: the artifact whose producing run to ask." },
          question: { type: "string", description: "The question." },
          quote: { type: "string", description: "A quoted passage the question is about." },
          thread: { type: "string", description: "The previous Explanation, for a follow-up." },
        },
        required: ["question"],
        additionalProperties: false,
      }),
      execute: async (a) => {
        const workItem = a.workItem || ctx.item;
        if (!workItem) return { error: "no work item: open one or name it" };
        const target = a.run || a.stage || a.artifact ? a : { ...a, run: ctx.run, thread: a.thread ?? ctx.explanation };
        try {
          const s = await explainer.explain({ ...target, workItem, question: a.question, quote: a.quote ?? ctx.selection, via: "rivet" });
          const answer = await s.done;
          return { agent: s.agent, run: s.run, workItem, explanation: s.explanation, answer };
        } catch (e) {
          return { error: e instanceof Error ? e.message : String(e) };
        }
      },
    }),
  };
}
