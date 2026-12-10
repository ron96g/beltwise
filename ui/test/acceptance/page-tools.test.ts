// Acceptance test for the WebMCP in-page tools (ADR-0107 §3, ADR-0100).
// Registry: acceptance/criteria.yaml (AC-M8-3).
import assert from "node:assert/strict";
import test from "node:test";

import type { ToolDefinition } from "@assistant-ui/react";

import { pageTools, pageToolkit, registerPageTools, type ModelContextLike, type PageToolDeps } from "../../src/lib/page-tools.ts";
import type { ItemDetail, ItemSummary, Transcript } from "../../src/lib/api.ts";

const items: ItemSummary[] = [
  { name: "item-1", namespace: "default", title: "Fix the flaky test", phase: "Running", stage: "verify", round: 1, message: "waiting" },
  { name: "item-2", namespace: "default", title: "Add dark mode", phase: "Done", stage: "done", round: 1, message: "shipped" },
];
const detail: ItemDetail = {
  item: { ...items[0]!, lastCheck: { name: "unit-tests", result: "pass", evidenceRef: "item-1-verify-r1" } },
  runs: [],
  checks: [{ name: "item-1-verify-r1", phase: "Succeeded", check: "unit-tests", commit: "c0ffee", result: "pass" }],
  workspaces: [],
  approvals: [],
  clarifications: [],
  outbox: [],
};
const transcript: Transcript = { run: "item-1-implement-r1", observed: [{ seq: 1, role: "model", content: "hi" }], reported: [] };

const REQUIRED = ["list_items", "open_item", "filter_items", "get_item_evidence", "get_transcript"];

// AC-M8-3: the dashboard registers WebMCP in-page tools with the official W3C polyfill and exposes the same tools to
// the chat as frontend tools, so the agent can navigate and act on the site.
test("AC-M8-3: the page-tool catalog is registered with WebMCP and exposed to the chat as frontend tools", async () => {
  const catalog = pageTools();
  const names = catalog.map((tool) => tool.name).sort();
  for (const required of REQUIRED) {
    assert.ok(names.includes(required), `missing page tool ${required}`);
  }

  // registerPageTools registers exactly the catalog, with the same input schemas, on the (fake) model context.
  const registered: Array<{ name: string; inputSchema: object | undefined }> = [];
  const fakeContext: ModelContextLike = {
    registerTool: (tool) => {
      registered.push({ name: tool.name, inputSchema: tool.inputSchema });
    },
  };
  const returned = registerPageTools(fakeContext, {});
  assert.deepEqual(
    registered.map((r) => r.name).sort(),
    names,
  );
  assert.deepEqual(
    returned.map((t) => t.name).sort(),
    names,
  );
  for (const tool of catalog) {
    const reg = registered.find((r) => r.name === tool.name);
    assert.ok(reg, `WebMCP did not register ${tool.name}`);
    assert.deepEqual(reg!.inputSchema, tool.inputSchema);
  }

  // The chat's frontend tools are the same catalog: same names, same input schemas.
  const toolkit = pageToolkit({});
  assert.deepEqual(Object.keys(toolkit).sort(), names);
  for (const tool of catalog) {
    const entry = toolkit[tool.name] as ToolDefinition | undefined;
    assert.ok(entry, `the chat did not get ${tool.name}`);
    assert.deepEqual(entry!.parameters, tool.inputSchema);
  }

  // The tools actuate the site through injected deps (no browser, no network): read the API and navigate.
  const navigated: string[] = [];
  const deps: PageToolDeps = {
    navigate: (path) => navigated.push(path),
    api: {
      getItems: async () => items,
      getItem: async () => detail,
      getTranscript: async () => transcript,
    },
  };
  const listItems = catalog.find((t) => t.name === "list_items")!;
  const listed = (await listItems.execute({ query: "flaky" }, deps)) as { count: number; items: Array<{ name: string }> };
  assert.equal(listed.count, 1);
  assert.equal(listed.items[0]!.name, "item-1");

  const openItem = catalog.find((t) => t.name === "open_item")!;
  openItem.execute({ name: "item-1" }, deps);
  assert.deepEqual(navigated, ["/items/item-1"]);

  const evidence = catalog.find((t) => t.name === "get_item_evidence")!;
  const got = (await evidence.execute({ name: "item-1" }, deps)) as { name: string; lastCheck: { result: string } };
  assert.equal(got.name, "item-1");
  assert.equal(got.lastCheck.result, "pass");
});
