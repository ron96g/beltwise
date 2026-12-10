// A fake control plane on a Unix socket for the entrypoint test: the model proxy (`/v1/chat/completions`, a scripted
// OpenAI SSE) and the MCP tool surface (`/mcp`), exactly as the real control plane serves them. It records the model
// requests and MCP tool calls so a test can assert the run reached both. Not production code.
import { createServer } from "node:http";
import { appendFileSync, rmSync, writeFileSync } from "node:fs";

const socketPath = process.argv[2];
if (!socketPath) {
  console.error("usage: control-unix-server.mjs <unix-socket-path>");
  process.exit(2);
}
rmSync(socketPath, { force: true });

// The scripted model: load the skill, publish the artifact over MCP, then finish with the declared output.
const SCRIPT = [
  { name: "skill", arguments: { id: "planning" } },
  { name: "factory_publish_artifact", arguments: { artifactType: "implementation-plan", content: '{"summary":"plan"}' } },
  { name: "finish", arguments: { summary: "the plan is ready", artifacts: [{ type: "implementation-plan", content: '{"summary":"plan"}' }] } },
];

const requestsFile = process.env.MODEL_REQUESTS_FILE;
const callsFile = process.env.MCP_CALLS_FILE;

const TOOLS = [
  { name: "publish_artifact", description: "Publish a typed artifact.", inputSchema: { type: "object", properties: { artifactType: { type: "string" }, content: { type: "string" } }, required: ["artifactType", "content"] } },
];

function nextCall(messages) {
  const called = new Set();
  for (const m of messages) for (const t of m.tool_calls ?? []) if (t.function?.name) called.add(t.function.name);
  return SCRIPT.find((c) => !called.has(c.name));
}

function completion(req, res, body) {
  if (requestsFile) appendFileSync(requestsFile, body + "\n");
  const parsed = JSON.parse(body || "{}");
  const call = nextCall(parsed.messages ?? []);
  res.writeHead(200, { "content-type": "text/event-stream", "cache-control": "no-cache" });
  const chunk = (delta, finish) =>
    res.write(
      `data: ${JSON.stringify({ id: "chatcmpl-fake", object: "chat.completion.chunk", created: 1, model: parsed.model ?? "model", choices: [{ index: 0, delta, finish_reason: finish }] })}\n\n`,
    );
  chunk({ role: "assistant", content: "" }, null);
  if (call) {
    chunk({ tool_calls: [{ index: 0, id: `call_${call.name}`, type: "function", function: { name: call.name, arguments: JSON.stringify(call.arguments) } }] }, null);
    chunk({}, "tool_calls");
  } else {
    chunk({ content: "done" }, null);
    chunk({}, "stop");
  }
  res.write("data: [DONE]\n\n");
  res.end();
}

function mcp(req, res, body) {
  let message;
  try {
    message = JSON.parse(body);
  } catch {
    res.writeHead(200, { "content-type": "application/json" }).end(JSON.stringify({ jsonrpc: "2.0", id: null, error: { code: -32700, message: "parse error" } }));
    return;
  }
  if (message.id === undefined) {
    res.writeHead(202).end();
    return;
  }
  const reply = (result) => res.writeHead(200, { "content-type": "application/json" }).end(JSON.stringify({ jsonrpc: "2.0", id: message.id, result }));
  if (message.method === "initialize") {
    reply({ protocolVersion: "2025-06-18", capabilities: { tools: {} }, serverInfo: { name: "factory", version: "1" } });
  } else if (message.method === "tools/list") {
    reply({ tools: TOOLS });
  } else if (message.method === "tools/call") {
    if (message.params?.name === "publish_artifact") recorded.add(String(message.params?.arguments?.artifactType ?? ""));
    if (callsFile) appendFileSync(callsFile, JSON.stringify({ name: message.params?.name ?? "", args: message.params?.arguments ?? {} }) + "\n");
    reply({ content: [{ type: "text", text: JSON.stringify({ accepted: true }) }], structuredContent: { accepted: true } });
  } else if (message.method === "ping") {
    reply({});
  } else {
    res.writeHead(200, { "content-type": "application/json" }).end(JSON.stringify({ jsonrpc: "2.0", id: message.id, error: { code: -32601, message: "method not found" } }));
  }
}

// The artifact types publish_artifact recorded, answered at /run/outputs (ADR-0176 §2): nothing is declared here, so
// the ledger reports only what was recorded and nothing missing.
const recorded = new Set();

const server = createServer((req, res) => {
  let body = "";
  req.on("data", (chunk) => (body += chunk));
  req.on("end", () => {
    if (req.url?.includes("/chat/completions")) completion(req, res, body);
    else if (req.url?.startsWith("/mcp")) mcp(req, res, body);
    else if (req.url?.startsWith("/run/outputs"))
      res.writeHead(200, { "content-type": "application/json" }).end(JSON.stringify({ declared: [...recorded], recorded: [...recorded], missing: [] }));
    else res.writeHead(404).end();
  });
});

server.listen(socketPath, () => {
  writeFileSync(socketPath + ".ready", "1");
  if (process.send) process.send("ready");
});
