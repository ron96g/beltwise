// A tiny MCP server over HTTP on a unix socket: the test double for the control plane's MCP endpoint (ADR-0119 §1).
// It speaks the Streamable-HTTP `application/json` form (one JSON-RPC message per POST) and exposes one `publish_artifact`
// tool plus `finish`. Tool calls are appended to `MCP_CALLS_FILE` so a test can assert the factory's tool was reached
// over MCP. Not production code.
import { createServer } from "node:http";
import { appendFileSync, rmSync } from "node:fs";

const socketPath = process.argv[2];
const callsFile = process.env.MCP_CALLS_FILE;
if (!socketPath) {
  console.error("usage: mcp-http-server.mjs <unix-socket-path>");
  process.exit(2);
}
rmSync(socketPath, { force: true });

const TOOLS = [
  { name: "publish_artifact", description: "Publish a typed artifact.", inputSchema: { type: "object", properties: { artifactType: { type: "string" }, content: { type: "string" } }, required: ["artifactType", "content"] } },
  { name: "finish", description: "Finish the run.", inputSchema: { type: "object", properties: { summary: { type: "string" } }, required: ["summary"] } },
];

function reply(id, result) {
  return JSON.stringify({ jsonrpc: "2.0", id, result });
}
function error(id, code, message) {
  return JSON.stringify({ jsonrpc: "2.0", id, error: { code, message } });
}

const server = createServer((req, res) => {
  if (req.method !== "POST") {
    res.writeHead(405).end();
    return;
  }
  if (!/^Bearer\s+\S+/.test(String(req.headers.authorization || ""))) {
    res.writeHead(401).end();
    return;
  }
  let body = "";
  req.on("data", (chunk) => (body += chunk));
  req.on("end", () => {
    let message;
    try {
      message = JSON.parse(body);
    } catch {
      res.writeHead(200, { "content-type": "application/json" }).end(error(null, -32700, "parse error"));
      return;
    }
    if (message.id === undefined) {
      res.writeHead(202).end();
      return;
    }
    let payload;
    switch (message.method) {
      case "initialize":
        payload = reply(message.id, { protocolVersion: "2025-06-18", capabilities: { tools: {} }, serverInfo: { name: "factory-fixture", version: "1" } });
        break;
      case "tools/list":
        payload = reply(message.id, { tools: TOOLS });
        break;
      case "tools/call": {
        const name = message.params?.name ?? "";
        const args = message.params?.arguments ?? {};
        if (callsFile) appendFileSync(callsFile, JSON.stringify({ name, args }) + "\n");
        const text = JSON.stringify({ accepted: true, name });
        payload = reply(message.id, { content: [{ type: "text", text }], structuredContent: { accepted: true, name } });
        break;
      }
      case "ping":
        payload = reply(message.id, {});
        break;
      default:
        payload = error(message.id, -32601, "method not found: " + message.method);
    }
    res.writeHead(200, { "content-type": "application/json" }).end(payload);
  });
});

server.listen(socketPath, () => {
  if (process.send) process.send("ready");
});
