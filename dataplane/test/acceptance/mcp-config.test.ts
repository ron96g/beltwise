import assert from "node:assert/strict";
import { mkdtempSync, mkdirSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import test from "node:test";

import { OpenCode } from "@opencode/sdk";

/**
 * The C4 seam, proven before C4 was built and kept as a regression guard: the same OpenCode config path the factory
 * uses for the materialized agent/skills (`config.content`, loaded above project config) also registers an **MCP
 * server** (`mcp.servers`). C4 now uses this path for the factory's own MCP server (`factoryMCPServer`); this test keeps
 * the raw seam (an arbitrary stdio server) proven independently of the factory's config.
 */

const ECHO_SERVER = join(dirname(fileURLToPath(import.meta.url)), "..", "fixtures", "mcp-echo-server.mjs");

test("C4 seam: config content registers a stdio MCP server that OpenCode connects to", async () => {
  const dataDir = mkdtempSync(join(tmpdir(), "factory-mcp-"));
  const directory = mkdtempSync(join(tmpdir(), "factory-session-"));
  const configDir = join(dataDir, "config");
  mkdirSync(configDir, { recursive: true });

  const content = { mcp: { servers: { echo: { type: "local", command: [process.execPath, ECHO_SERVER] } } } };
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
      server = list.data.find((s) => s.name === "echo");
      if (server?.status.status !== "connected") await new Promise((resolve) => setTimeout(resolve, 250));
    }
    assert.ok(server, "the configured MCP server is registered");
    assert.equal(server.status.status, "connected", "OpenCode connected to the stdio MCP server");
  } finally {
    await oc.close();
  }
});
