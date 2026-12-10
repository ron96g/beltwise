import assert from "node:assert/strict";
import { spawn, type ChildProcess } from "node:child_process";
import { existsSync, mkdtempSync, readFileSync, mkdirSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import test from "node:test";

import { OpenCode } from "@opencode/sdk";

import { factoryMCPServer, MCP_SHIM } from "../../src/runner/opencode/sdk.ts";

/**
 * Acceptance tests for C4 (ADR-0119): the data plane reaches the factory's tools as an MCP server. The sandbox has no
 * network, so a stdio shim proxies MCP to the control-plane socket; OpenCode registers the factory's MCP server through
 * that shim. The factory does not disable Code Mode (ADR-0119 §4).
 */

const FIXTURE = join(dirname(fileURLToPath(import.meta.url)), "..", "fixtures", "mcp-http-server.mjs");

/** Start the fixture MCP-over-HTTP server on a unix socket and resolve when it is listening. */
function startFixture(socketPath: string, callsFile: string): Promise<ChildProcess> {
  return new Promise((resolve, reject) => {
    const child = spawn(process.execPath, [FIXTURE, socketPath], {
      env: { ...process.env, MCP_CALLS_FILE: callsFile },
      stdio: ["ignore", "ignore", "inherit", "ipc"],
    });
    child.on("message", (message) => {
      if (message === "ready") resolve(child);
    });
    child.on("error", reject);
  });
}

/** A newline-delimited JSON-RPC client over a child process's stdio. */
class StdioRpc {
  private buffer = "";
  private readonly waiters: ((message: unknown) => void)[] = [];
  private readonly child: ChildProcess;

  constructor(child: ChildProcess) {
    this.child = child;
    child.stdout!.setEncoding("utf8");
    child.stdout!.on("data", (chunk: string) => {
      this.buffer += chunk;
      let index;
      while ((index = this.buffer.indexOf("\n")) >= 0) {
        const line = this.buffer.slice(0, index);
        this.buffer = this.buffer.slice(index + 1);
        if (!line.trim()) continue;
        const waiter = this.waiters.shift();
        if (waiter) waiter(JSON.parse(line));
      }
    });
  }

  send(message: unknown): void {
    this.child.stdin!.write(JSON.stringify(message) + "\n");
  }

  next(): Promise<Record<string, any>> {
    return new Promise((resolve) => this.waiters.push(resolve as (message: unknown) => void));
  }
}

test("AC-C4-2: the stdio shim proxies MCP to the control-plane socket", async () => {
  const dir = mkdtempSync(join(tmpdir(), "factory-mcp-shim-"));
  const socketPath = join(dir, "control.sock");
  const callsFile = join(dir, "calls.jsonl");
  const fixture = await startFixture(socketPath, callsFile);

  const shim = spawn(process.execPath, [MCP_SHIM], {
    env: { ...process.env, FACTORY_SOCKET: socketPath, FACTORY_TOKEN: "run-token" },
    stdio: ["pipe", "pipe", "inherit"],
  });
  const rpc = new StdioRpc(shim);
  try {
    rpc.send({ jsonrpc: "2.0", id: 1, method: "initialize", params: {} });
    const init = await rpc.next();
    assert.equal(init.result.serverInfo.name, "factory-fixture", "the shim proxied initialize to the MCP endpoint");

    rpc.send({ jsonrpc: "2.0", id: 2, method: "tools/list" });
    const list = await rpc.next();
    const names = (list.result.tools as { name: string }[]).map((t) => t.name);
    assert.ok(names.includes("publish_artifact"), `tools/list = ${JSON.stringify(names)}`);

    rpc.send({ jsonrpc: "2.0", id: 3, method: "tools/call", params: { name: "publish_artifact", arguments: { artifactType: "spec", content: "# Spec" } } });
    const call = await rpc.next();
    assert.equal(call.result.structuredContent.accepted, true, "the tool call was proxied and its result returned");

    // The factory's tool was reached over MCP: the endpoint recorded the call.
    assert.ok(existsSync(callsFile), "the MCP endpoint recorded the tool call");
    const recorded = JSON.parse(readFileSync(callsFile, "utf8").trim().split("\n")[0]!);
    assert.equal(recorded.name, "publish_artifact");
  } finally {
    shim.kill();
    fixture.kill();
  }
});

test("AC-C4-2: OpenCode registers the factory's MCP server through the shim and connects", async () => {
  const dir = mkdtempSync(join(tmpdir(), "factory-mcp-"));
  const socketPath = join(dir, "control.sock");
  const callsFile = join(dir, "calls.jsonl");
  const fixture = await startFixture(socketPath, callsFile);

  const dataDir = mkdtempSync(join(tmpdir(), "factory-mcp-data-"));
  const directory = mkdtempSync(join(tmpdir(), "factory-session-"));
  const configDir = join(dataDir, "config");
  mkdirSync(configDir, { recursive: true });

  // The socket is a sandbox fact, passed in the environment by the backend (ADR-0119 §6) — not carried in the job.
  const previousSocket = process.env.FACTORY_SOCKET;
  process.env.FACTORY_SOCKET = socketPath;
  const content = { mcp: { servers: { factory: factoryMCPServer({ token: "run-token" }) } } };
  const oc = await OpenCode.create({
    config: { claude: false, directory: configDir, content: JSON.stringify(content) },
    database: { path: join(dataDir, "opencode.db") },
    fs: { filewatcher: false },
    models: { fetch: false },
  });
  try {
    const loc = { location: { directory } };
    await oc.plugin.list(loc); // boots the Location and activates its plugins
    let server: { name: string; status: { status: string } } | undefined;
    for (let i = 0; i < 40 && server?.status.status !== "connected"; i++) {
      const list = await oc.mcp.list(loc);
      server = list.data.find((s) => s.name === "factory");
      if (server?.status.status !== "connected") await new Promise((resolve) => setTimeout(resolve, 250));
    }
    assert.ok(server, "the factory MCP server is registered");
    assert.equal(server.status.status, "connected", "OpenCode connected to the factory's MCP server through the shim");
  } finally {
    await oc.close();
    fixture.kill();
    if (previousSocket === undefined) delete process.env.FACTORY_SOCKET;
    else process.env.FACTORY_SOCKET = previousSocket;
  }
});

test("AC-C4-2: the factory's MCP server config uses the shim and does not disable Code Mode", () => {
  const previousSocket = process.env.FACTORY_SOCKET;
  process.env.FACTORY_SOCKET = "/tmp/control.sock";
  try {
    const server = factoryMCPServer({ token: "t" });
    assert.deepEqual(server.command, [process.execPath, MCP_SHIM]);
    assert.deepEqual(server.environment, { FACTORY_SOCKET: "/tmp/control.sock", FACTORY_TOKEN: "t" });
    // The factory never sets `codemode: false`; Code Mode is off because the permissions deny `execute` (a deferred
    // optional optimization, ADR-0119 §4).
    assert.notEqual(server.codemode, false);
    assert.equal("codemode" in server, false);
  } finally {
    if (previousSocket === undefined) delete process.env.FACTORY_SOCKET;
    else process.env.FACTORY_SOCKET = previousSocket;
  }
});
