import assert from "node:assert/strict";
import { test } from "node:test";

import { mermaidFence } from "./mermaid";

test("mermaidFence wraps the diagram in mermaid fences", () => {
  assert.equal(mermaidFence("flowchart LR\n  A --> B"), "```mermaid\nflowchart LR\n  A --> B\n```\n");
});

test("mermaidFence does not double a trailing newline", () => {
  assert.equal(mermaidFence("sequenceDiagram\n  A->>B: hi\n\n"), "```mermaid\nsequenceDiagram\n  A->>B: hi\n```\n");
});
