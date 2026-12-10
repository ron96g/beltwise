import { createServer, type Server } from "node:http";

/**
 * A fake model proxy + tool surface for data-plane tests (the "fake control plane" of the boundary contract).
 * It records what a runner calls, so a data-plane test can assert the boundary was used. Never wired in a real
 * deployment. The model proxy mirrors the real one (ADR-0110 §1): it streams an OpenAI-shaped SSE completion with
 * `content-type: text/event-stream`, not a buffered JSON body.
 */
export class FakeControlPlane {
  modelCalls = 0;
  /** The request bodies the model proxy received, so a test can assert the prompt the model saw (AC-M16-5). */
  modelRequests: string[] = [];
  toolCalls: string[] = [];
  /** The run's declared outputs, as the factory knows them (served at `/run/outputs`, ADR-0176 §2). */
  declaredOutputs: string[] = [];
  /** The artifact types `publish_artifact` recorded. */
  readonly recorded = new Set<string>();
  /** Types `publish_artifact` refuses (answered `accepted: false`, nothing recorded). */
  readonly refuse = new Set<string>();
  /** A delay before `publish_artifact` answers, to model a slow publish. */
  publishDelayMs = 0;
  /** The order the factory saw things in: `publish:<type>` when recorded, `outputs` per ledger query. */
  readonly log: string[] = [];
  private server?: Server;

  /** Start the fake and return its base URL. */
  async listen(): Promise<string> {
    this.server = createServer((req, res) => {
      let body = "";
      req.on("data", (chunk) => (body += chunk));
      req.on("end", () => {
        if (req.url?.startsWith("/v1/chat/completions")) {
          this.modelCalls += 1;
          this.modelRequests.push(body);
          res.writeHead(200, { "content-type": "text/event-stream", "cache-control": "no-cache" });
          const chunk = (delta: object, finish: string | null) =>
            `data: ${JSON.stringify({
              id: "chatcmpl-fake",
              object: "chat.completion.chunk",
              created: 1,
              model: "tier:coding",
              choices: [{ index: 0, delta, finish_reason: finish }],
            })}\n\n`;
          res.write(chunk({ role: "assistant", content: "" }, null));
          res.write(chunk({ content: "ok" }, null));
          res.write(chunk({}, "stop"));
          res.write("data: [DONE]\n\n");
          res.end();
          return;
        }
        if (req.url?.startsWith("/run/outputs")) {
          this.log.push("outputs");
          const missing = this.declaredOutputs.filter((t) => !this.recorded.has(t));
          res.writeHead(200, { "content-type": "application/json" })
            .end(JSON.stringify({ declared: this.declaredOutputs, recorded: [...this.recorded], missing }));
          return;
        }
        if (req.url?.startsWith("/mcp")) {
          // The factory's scoped tool surface (interface 3) is served as MCP (ADR-0119). Record the tool call so a test
          // can assert the boundary was used.
          const msg = JSON.parse(body || "{}") as { id?: unknown; method?: string; params?: { name?: string } };
          if (msg.id === undefined) {
            res.writeHead(202).end();
            return;
          }
          const ok = (result: unknown) =>
            res.writeHead(200, { "content-type": "application/json" }).end(JSON.stringify({ jsonrpc: "2.0", id: msg.id, result }));
          if (msg.method === "initialize") {
            ok({ protocolVersion: "2025-06-18", capabilities: { tools: {} }, serverInfo: { name: "fake", version: "1" } });
            return;
          }
          if (msg.method === "tools/list") {
            ok({ tools: [] });
            return;
          }
          if (msg.method === "tools/call") {
            const name = msg.params?.name ?? "";
            this.toolCalls.push(name);
            if (name !== "publish_artifact") {
              ok({ content: [{ type: "text", text: "ok" }] });
              return;
            }
            const type = String((msg.params as { arguments?: { artifactType?: unknown } }).arguments?.artifactType ?? "");
            setTimeout(() => {
              if (this.refuse.has(type)) {
                ok({ content: [{ type: "text", text: JSON.stringify({ accepted: false, reason: "refused" }) }] });
                return;
              }
              this.recorded.add(type);
              this.log.push(`publish:${type}`);
              ok({ content: [{ type: "text", text: JSON.stringify({ accepted: true }) }] });
            }, this.publishDelayMs);
            return;
          }
          res.writeHead(200, { "content-type": "application/json" }).end(JSON.stringify({ jsonrpc: "2.0", id: msg.id, error: { code: -32601, message: "method not found" } }));
          return;
        }
        res.writeHead(404).end();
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
}
