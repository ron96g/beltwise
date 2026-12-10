import { createServer, type Server } from "node:http";

/**
 * A scripted OpenAI-compatible model server for the real-SDK acceptance test (the "fake control plane" side of the
 * model proxy). Unlike the hermetic `FakeControlPlane`, it emits OpenAI streaming tool calls so the **real**
 * `@opencode/sdk` host can drive an actual agent loop: the first request is answered with the next scripted tool call,
 * and once the script is exhausted a plain assistant message lets the session go idle. It records every request body so
 * a test can assert exactly what the model saw. Never wired in a real deployment.
 */

export interface FakeToolCall {
  name: string;
  arguments: Record<string, unknown>;
}

/** A scripted upstream failure: every request is answered with this status and body (ADR-0125). */
export interface FakeModelError {
  status: number;
  body: string;
  /** Extra response headers (e.g. `Retry-After`, which the proxy forwards and OpenCode surfaces, ADR-0125/ADR-0201). */
  headers?: Record<string, string>;
}

/** One message shape as OpenCode sends it (only the fields the fake inspects). */
interface ModelMessage {
  role?: string;
  content?: unknown;
  tool_calls?: { function?: { name?: string } }[];
}

export class FakeModelServer {
  /** Every request body, in order, so a test can assert the prompt the model saw. */
  readonly requests: string[] = [];
  private readonly script: FakeToolCall[];
  /** The reply a child (subagent) session gets, so a subagent launch can be driven (AC-M16-7). */
  private readonly childReply: string;
  /** When set, every request is answered with this failure instead of a completion (AC-C5-4). */
  private readonly error?: FakeModelError;
  private server?: Server;

  constructor(script: FakeToolCall[], options: { childReply?: string; error?: FakeModelError } = {}) {
    this.script = script;
    this.childReply = options.childReply ?? "SUBAGENT-REPORT: the child's findings.";
    this.error = options.error;
  }

  /** Start the server and return its base URL (the provider's `baseURL`). */
  async listen(): Promise<string> {
    this.server = createServer((req, res) => {
      let body = "";
      req.on("data", (chunk) => (body += chunk));
      req.on("end", () => {
        // The openai-compatible package posts to `/chat/completions`; the factory proxy also serves `/v1/chat/completions`.
        if (!req.url?.includes("/chat/completions")) {
          res.writeHead(404).end();
          return;
        }
        this.requests.push(body);
        // A scripted upstream failure is answered before any completion, so a test can drive the host's failure path
        // (AC-C5-4): the status and body are exactly what the model proxy would return for a provider error.
        if (this.error) {
          res.writeHead(this.error.status, { "content-type": "application/json", ...this.error.headers });
          res.end(this.error.body);
          return;
        }
        const parsed = JSON.parse(body || "{}") as { model?: string; messages?: ModelMessage[] };
        const isChild = JSON.stringify(parsed.messages ?? []).includes("You are a subagent spawned by another session");
        const call = isChild ? undefined : this.next(parsed.messages ?? []);
        res.writeHead(200, { "content-type": "text/event-stream", "cache-control": "no-cache" });
        const chunk = (delta: object, finish: string | null): void => {
          res.write(
            `data: ${JSON.stringify({
              id: "chatcmpl-fake",
              object: "chat.completion.chunk",
              created: 1,
              model: parsed.model ?? "model",
              choices: [{ index: 0, delta, finish_reason: finish }],
            })}\n\n`,
          );
        };
        chunk({ role: "assistant", content: "" }, null);
        if (isChild) {
          // A subagent's child session answers with its report (the only thing that returns to the parent, ADR-0118 §6).
          chunk({ content: this.childReply }, null);
          chunk({}, "stop");
        } else if (call) {
          chunk(
            { tool_calls: [{ index: 0, id: `call_${call.name}`, type: "function", function: { name: call.name, arguments: JSON.stringify(call.arguments) } }] },
            null,
          );
          chunk({}, "tool_calls");
        } else {
          chunk({ content: "done" }, null);
          chunk({}, "stop");
        }
        res.write("data: [DONE]\n\n");
        res.end();
      });
    });
    await new Promise<void>((resolve) => this.server!.listen(0, "127.0.0.1", resolve));
    const address = this.server.address();
    const port = typeof address === "object" && address ? address.port : 0;
    return `http://127.0.0.1:${port}`;
  }

  async close(): Promise<void> {
    await new Promise<void>((resolve) => this.server?.close(() => resolve()));
  }

  /** The next tool call to emit: the scripted call for this step, or none once every scripted call has been made. */
  private next(messages: ModelMessage[]): FakeToolCall | undefined {
    const called = new Set<string>();
    for (const message of messages) {
      for (const toolCall of message.tool_calls ?? []) {
        if (toolCall.function?.name) called.add(toolCall.function.name);
      }
    }
    return this.script.find((call) => !called.has(call.name));
  }
}
