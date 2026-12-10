// The factory's MCP shim (ADR-0119 §6). The sandbox has no network, so OpenCode cannot reach the control-plane MCP
// endpoint directly. This small stdio MCP server runs inside the sandbox: it reads newline-delimited JSON-RPC from
// stdin (what OpenCode's stdio MCP client speaks) and proxies each message to the control-plane MCP endpoint over the
// runner's transport (the control unix socket under bwrap, the runtime listener's URL in a runner pod, ADR-0187 §9),
// then writes the reply to stdout. MCP is transport, not authority: the run-scoped token in the
// environment authorizes every call (ADR-0119 §5), and no provider secret ever enters the sandbox (rule 16).
import { factoryRequest, transportFromEnv } from "./transport.mjs";

const transport = transportFromEnv();
const token = process.env.FACTORY_TOKEN || "";
const path = process.env.FACTORY_MCP_PATH || "/mcp";

/** POST one JSON-RPC message to the control-plane MCP endpoint. */
function post(body) {
  return new Promise((resolve, reject) => {
    const req = factoryRequest(
      transport,
      {
        path,
        method: "POST",
        headers: { "content-type": "application/json", accept: "application/json, text/event-stream", authorization: `Bearer ${token}` },
      },
      (res) => {
        let data = "";
        res.setEncoding("utf8");
        res.on("data", (chunk) => (data += chunk));
        res.on("end", () => resolve({ status: res.statusCode, headers: res.headers, body: data }));
      },
    );
    req.on("error", reject);
    req.end(body);
  });
}

/** Decode the endpoint's reply: a JSON body, or an SSE stream's first `data:` message. */
function decode(res) {
  const contentType = String(res.headers["content-type"] || "").split(";")[0].trim();
  if (contentType === "text/event-stream") {
    for (const line of res.body.split("\n")) {
      if (!line.startsWith("data:")) continue;
      const payload = line.slice(5).trim();
      if (!payload || payload === "[DONE]") continue;
      try {
        return JSON.parse(payload);
      } catch {
        /* keep looking */
      }
    }
    return null;
  }
  if (!res.body) return null;
  return JSON.parse(res.body);
}

/** Proxy one message and write the reply (nothing for a notification, unless the endpoint failed). */
async function handle(message, raw) {
  let reply;
  try {
    const res = await post(raw);
    reply = decode(res);
    if (!reply && message.id !== undefined) {
      reply = { jsonrpc: "2.0", id: message.id, error: { code: -32603, message: `MCP endpoint returned ${res.status}` } };
    }
  } catch (err) {
    if (message.id === undefined) return;
    reply = { jsonrpc: "2.0", id: message.id, error: { code: -32603, message: String(err) } };
  }
  if (reply) process.stdout.write(JSON.stringify(reply) + "\n");
}

let buffer = "";
let queue = Promise.resolve();
process.stdin.setEncoding("utf8");
process.stdin.on("data", (chunk) => {
  buffer += chunk;
  let index;
  while ((index = buffer.indexOf("\n")) >= 0) {
    const line = buffer.slice(0, index);
    buffer = buffer.slice(index + 1);
    if (!line.trim()) continue;
    let message;
    try {
      message = JSON.parse(line);
    } catch {
      continue;
    }
    queue = queue.then(() => handle(message, line));
  }
});
process.stdin.on("end", () => {
  queue.finally(() => process.exit(0));
});
