import assert from "node:assert/strict";
import { mkdtempSync, readFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";

import { DiscussionHost, readMessages, type DiscussionIn, type DiscussionOut } from "../../src/runner/discussion.ts";
import type { Conversation, ConversationRuntime, OpenCodeSessionRequest } from "../../src/runner/opencode/runtime.ts";

/**
 * M40 (ADR-0191 §1): the data plane's serve-turns mode. The host is driven over the newline-delimited protocol with a
 * fake conversation runtime (the OpenCode seam), so the protocol, the read-only materialization and the per-turn events
 * are proven without OpenCode; the real host in bwrap is proven by the control plane's AC-M40-5.
 */
class FakeConversations implements ConversationRuntime {
  readonly prompts: string[] = [];
  opened = 0;
  closed = 0;
  request?: OpenCodeSessionRequest;

  async converse(request: OpenCodeSessionRequest): Promise<Conversation> {
    this.opened++;
    this.request = request;
    return {
      turn: async (text, onText) => {
        this.prompts.push(text);
        await request.report({ seq: 1, role: "tool-call", content: JSON.stringify({ tool: "read", arguments: { filePath: "foo.go", offset: 60, limit: 10 } }) });
        await request.report({ seq: 2, role: "tool-result", content: "ok" });
        onText("foo.go:67 ");
        onText("returns early.");
        return "foo.go:67 returns early.";
      },
      close: async () => {
        this.closed++;
      },
    };
  }
}

async function* lines(...messages: DiscussionIn[]): AsyncIterable<string> {
  for (const m of messages) yield `${JSON.stringify(m)}\n`;
}

test("AC-M40-9: the discussion host serves turns over newline-delimited JSON, read-only", async () => {
  const dir = mkdtempSync(join(tmpdir(), "m40-"));
  const runtime = new FakeConversations();
  const out: DiscussionOut[] = [];
  await new DiscussionHost(runtime, dir).serve(
    {
      agent: { id: "discussion", system: "You discuss.", tools: ["read", "grep", "glob", "edit", "bash", "propose_review_finding"] },
      skills: [{ id: "review-discussion", description: "discuss", instructions: "body" }],
      inputs: [{ type: "pr-review-report", content: "{}" }],
      repositories: ["demo"],
      model: { baseUrl: "http://127.0.0.1:1/v1", name: "tier:standard" },
      token: "tok",
    },
    readMessages(lines({ type: "turn", turn: "t1", text: "check foo.go line 67" }, { type: "turn", turn: "t2", text: "and why?" }, { type: "close" })),
    (m) => out.push(m),
  );

  assert.equal(out[0].type, "ready", "the host announces ready before any turn");
  assert.equal(runtime.opened, 1, "one session answers every turn");
  assert.equal(runtime.closed, 1, "close stops the session");

  // The agent is materialized read-only: no edit or shell tool is allowed, whatever it declares.
  const agent = readFileSync(join(dir, ".opencode/agents/discussion.md"), "utf8");
  const allows = [...agent.matchAll(/action: "([^"]+)"\n\s+resource: "\*"\n\s+effect: "allow"/g)].map((m) => m[1]);
  assert.ok(allows.includes("read") && allows.includes("grep") && allows.includes("glob"));
  assert.ok(!allows.includes("edit") && !allows.includes("bash") && !allows.includes("shell"), `no write tool: ${allows}`);
  assert.match(agent, /factory_propose_review_finding/);

  // The first turn carries the input index; later turns only the human's text.
  assert.match(runtime.prompts[0], /pr-review-report/);
  assert.match(runtime.prompts[0], /check foo.go line 67$/);
  assert.equal(runtime.prompts[1], "and why?");

  const t1 = out.filter((m) => "turn" in m && m.turn === "t1");
  assert.deepEqual(
    t1.map((m) => (m.type === "event" ? m.event.kind : m.type)),
    ["tool-call", "tool-result", "text", "text", "turn-end"],
  );
  const call = t1[0];
  assert.ok(call.type === "event" && call.event.tool === "read" && (call.event.input as { filePath: string }).filePath === "foo.go");
  const end = t1.at(-1)!;
  assert.ok(end.type === "turn-end" && end.text === "foo.go:67 returns early.");
  assert.ok(out.some((m) => m.type === "turn-end" && m.turn === "t2"));
});

test("AC-M40-9: a host that cannot start reports failed", async () => {
  const dir = mkdtempSync(join(tmpdir(), "m40-"));
  const broken: ConversationRuntime = { converse: async () => Promise.reject(new Error("no model")) };
  const out: DiscussionOut[] = [];
  await new DiscussionHost(broken, dir).serve(
    { agent: { id: "discussion", system: "x" }, model: { baseUrl: "", name: "tier:standard" }, token: "t" },
    readMessages(lines()),
    (m) => out.push(m),
  );
  assert.deepEqual(out, [{ type: "failed", message: "no model" }]);
});

test("AC-M40-13: a turn of a new conversation starts a fresh session in the same host", async () => {
  const dir = mkdtempSync(join(tmpdir(), "m40-"));
  const runtime = new FakeConversations();
  const out: DiscussionOut[] = [];
  await new DiscussionHost(runtime, dir).serve(
    { agent: { id: "discussion", system: "x", tools: ["read"] }, inputs: [{ type: "signal", content: "{}" }], model: { baseUrl: "", name: "tier:coding" }, token: "t" },
    readMessages(
      lines(
        { type: "turn", turn: "t1", text: "first", conversation: 0 },
        { type: "turn", turn: "t2", text: "second", conversation: 0 },
        { type: "turn", turn: "t3", text: "fresh", conversation: 1 },
        { type: "close" },
      ),
    ),
    (m) => out.push(m),
  );
  assert.equal(out.filter((m) => m.type === "ready").length, 1, "the host started once");
  assert.equal(runtime.opened, 2, "the new conversation opened a second session in the same process");
  assert.equal(runtime.closed, 2, "the old session was closed, then the new one at close");
  assert.equal(runtime.prompts[1], "second");
  assert.match(runtime.prompts[2], /signal[\s\S]*fresh$/, "the fresh conversation gets the input index again");
});
