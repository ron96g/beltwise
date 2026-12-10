// The explain route (ADR-0144 §4): the selection popover asks the agent that produced a passage, and the answer streams
// back as plain text. Read-only: the Explainer has no write tool, and no AgentRun is created.

import { ExplainError, HTTPExplainer } from "../../../lib/explain/explainer";
import type { ExplainRequest } from "../../../lib/explain/port";

export const runtime = "nodejs";

const MAX_BODY = 1 << 16;

export async function POST(req: Request): Promise<Response> {
  const raw = await req.text();
  if (raw.length > MAX_BODY) return new Response("payload too large", { status: 413 });
  let body: Partial<ExplainRequest>;
  try {
    body = JSON.parse(raw) as Partial<ExplainRequest>;
  } catch {
    return new Response("bad request", { status: 400 });
  }
  if (!body.workItem || !body.question?.trim()) return new Response("workItem and question are required", { status: 400 });
  try {
    const s = await new HTTPExplainer().explain({
      workItem: body.workItem,
      run: body.run,
      stage: body.stage,
      step: body.step,
      artifact: body.artifact,
      question: body.question,
      quote: body.quote,
      thread: body.thread,
      via: "popover",
    });
    const enc = new TextEncoder();
    const stream = new ReadableStream<Uint8Array>({
      async start(controller) {
        try {
          for await (const chunk of s.text) controller.enqueue(enc.encode(chunk));
          await s.done;
        } catch (e) {
          controller.enqueue(enc.encode(`\n\n[the answer failed: ${e instanceof Error ? e.message : String(e)}]`));
        }
        controller.close();
      },
    });
    return new Response(stream, {
      headers: { "content-type": "text/plain; charset=utf-8", "cache-control": "no-store", "x-explanation": s.explanation, "x-agent": s.agent, "x-run": s.run },
    });
  } catch (e) {
    const status = e instanceof ExplainError ? e.status : 502;
    return new Response(e instanceof Error ? e.message : String(e), { status });
  }
}
