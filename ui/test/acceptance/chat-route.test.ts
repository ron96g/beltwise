// Acceptance test for the chat route through the model proxy (ADR-0107 §2, ADR-0100).
// Registry: acceptance/criteria.yaml (AC-M8-2).
import assert from "node:assert/strict";
import { createServer, type IncomingMessage, type ServerResponse } from "node:http";
import type { AddressInfo } from "node:net";
import test from "node:test";

import { buildChatModel, chatModelConfig } from "../../src/lib/model.ts";
import { POST } from "../../src/app/api/chat/route.ts";

// readBody drains a request body (the route sends JSON to the proxy and the session endpoint).
async function readBody(req: IncomingMessage): Promise<string> {
  const chunks: Buffer[] = [];
  for await (const chunk of req) {
    chunks.push(chunk as Buffer);
  }
  return Buffer.concat(chunks).toString("utf8");
}

interface Captured {
  method: string;
  url: string;
  authorization: string | undefined;
  body: string;
}

/** A tiny OpenAI-compatible stub that records the call and streams one canned chunk. */
function proxyStub(calls: Captured[]) {
  return createServer((req: IncomingMessage, res: ServerResponse) => {
    void readBody(req).then((body) => {
      calls.push({ method: req.method ?? "", url: req.url ?? "", authorization: req.headers.authorization, body });
      res.writeHead(200, { "content-type": "text/event-stream" });
      const chunk = (delta: object, finish: string | null) =>
        `data: ${JSON.stringify({
          id: "c1",
          object: "chat.completion.chunk",
          created: 1,
          model: "tier:fast",
          choices: [{ index: 0, delta, finish_reason: finish }],
        })}\n\n`;
      res.write(chunk({ role: "assistant", content: "hello" }, null));
      res.write(chunk({}, "stop"));
      res.write("data: [DONE]\n\n");
      res.end();
    });
  });
}

/** A control-plane stub that serves the chat-session endpoint. */
function controlStub(requests: string[], session: object) {
  return createServer((req: IncomingMessage, res: ServerResponse) => {
    void readBody(req).then(() => {
      requests.push(`${req.method} ${req.url}`);
      res.writeHead(200, { "content-type": "application/json" });
      res.end(JSON.stringify(session));
    });
  });
}

async function listen(server: ReturnType<typeof createServer>): Promise<string> {
  await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", resolve));
  const { port } = server.address() as AddressInfo;
  return `http://127.0.0.1:${port}`;
}

// AC-M8-2: the chat streams a reply from the factory's model proxy through a Next route; the proxy is the only model
// path and records the usage.
test("AC-M8-2: the chat route reaches the model only through the factory proxy with a scoped token", async () => {
  // The pure helper: it builds the client from FACTORY_MODEL_PROXY and the model from the session.
  const env = { FACTORY_MODEL_PROXY: "http://proxy.test:9999" };
  const config = chatModelConfig(env, { model: "tier:fast", proxyBaseUrl: "http://ignored.test" });
  assert.equal(config.baseURL, "http://proxy.test:9999"); // the proxy is the only base URL
  assert.equal(config.model, "tier:fast");
  assert.equal(chatModelConfig({}, { proxyBaseUrl: "http://session.test" }).baseURL, "http://session.test");
  assert.equal(chatModelConfig({}, undefined).baseURL, "http://127.0.0.1:8082"); // the loopback default
  const built = buildChatModel(config, "tok");
  assert.equal(built.modelId, "tier:fast");

  const proxyCalls: Captured[] = [];
  const controlRequests: string[] = [];
  const proxy = proxyStub(proxyCalls);
  const control = controlStub(controlRequests, { token: "tok-123", model: "tier:fast", proxyBaseUrl: "" });
  const proxyURL = await listen(proxy);
  const controlURL = await listen(control);

  const prevProxy = process.env.FACTORY_MODEL_PROXY;
  const prevUI = process.env.FACTORY_UI_API;
  process.env.FACTORY_MODEL_PROXY = proxyURL;
  process.env.FACTORY_UI_API = controlURL;
  try {
    const request = new Request("http://localhost/api/chat", {
      method: "POST",
      headers: { "content-type": "application/json" },
      body: JSON.stringify({
        messages: [{ id: "m1", role: "user", parts: [{ type: "text", text: "hello" }] }],
      }),
    });

    const response = await POST(request);
    // Drive the stream so the model call is actually made.
    await response.text();

    // The control plane issued the scoped token before the model was called.
    assert.deepEqual(controlRequests, ["POST /api/v1/chat/sessions"]);

    // The only model path is the factory proxy, called with the scoped token as the bearer credential.
    assert.equal(proxyCalls.length, 1);
    const call = proxyCalls[0]!;
    assert.equal(call.method, "POST");
    assert.equal(call.url, "/chat/completions");
    assert.equal(call.authorization, "Bearer tok-123");
    assert.match(call.body, /tier:fast/);
  } finally {
    process.env.FACTORY_MODEL_PROXY = prevProxy;
    process.env.FACTORY_UI_API = prevUI;
    proxy.close();
    control.close();
  }
});

// AC-M8-2: the chat route bounds the request body before it parses it (an unauthenticated surface).
test("AC-M8-2: the chat route rejects an oversized request body before parsing it", async () => {
  const request = new Request("http://localhost/api/chat", {
    method: "POST",
    headers: { "content-type": "application/json" },
    body: JSON.stringify({ messages: [{ id: "m1", role: "user", parts: [{ type: "text", text: "x".repeat((1 << 20) + 1) }] }] }),
  });
  const response = await POST(request);
  assert.equal(response.status, 413);
});
