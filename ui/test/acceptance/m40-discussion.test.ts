// Acceptance tests for M40 — discuss a work item (ADR-0191): the console's proxy forwards exactly the discussion routes.

import assert from "node:assert/strict";
import { test } from "node:test";

import { POST, isDiscussionPostPath } from "../../src/app/api/ui/[...path]/route";
import { composeMessage, sendOnEnter, visibleProposals, type DiscussionProposal } from "../../src/lib/discussion";

const split = (p: string) => p.split("/").filter(Boolean);

test("AC-M40-11: the proxy forwards exactly the discussion write routes", () => {
  for (const ok of [
    "api/v1/workitems/item-1/discussion",
    "api/v1/discussions/item-1-discussion/turns",
    "api/v1/discussions/item-1-discussion/reset",
    "api/v1/discussions/item-1-discussion/proposals/p-1/confirm",
    "api/v1/discussions/item-1-discussion/proposals/p-1/discard",
  ])
    assert.ok(isDiscussionPostPath(split(ok)), ok);
  for (const no of [
    "api/v1/discussions/item-1-discussion",
    "api/v1/discussions/item-1-discussion/close",
    "api/v1/discussions/item-1-discussion/proposals/p-1/approve",
    "api/v1/discussions/item-1-discussion/proposals/p-1",
    "api/v1/workitems/item-1/discussion/extra",
    "api/v1/approvals/a/discussion",
  ])
    assert.ok(!isDiscussionPostPath(split(no)), no);
});

test("AC-M40-11: a turn's answer streams through the proxy unbuffered; other discussion-shaped POSTs are 404", async () => {
  const original = globalThis.fetch;
  let forwarded = "";
  globalThis.fetch = (async (url: string | URL) => {
    forwarded = String(url);
    const stream = new ReadableStream<Uint8Array>({
      start(c) {
        c.enqueue(new TextEncoder().encode('data: {"kind":"text","text":"hi"}\n\n'));
        c.close();
      },
    });
    return new Response(stream, { status: 200, headers: { "content-type": "text/event-stream" } });
  }) as typeof fetch;
  try {
    const req = new Request("http://console/api/ui/api/v1/discussions/d/turns", { method: "POST", body: '{"text":"why?"}' });
    const res = await POST(req, { params: Promise.resolve({ path: split("api/v1/discussions/d/turns") }) });
    assert.equal(res.headers.get("content-type"), "text/event-stream");
    assert.match(await res.text(), /"text":"hi"/);
    assert.match(forwarded, /\/api\/v1\/discussions\/d\/turns$/);
    const bad = await POST(new Request("http://console/x", { method: "POST", body: "{}" }), {
      params: Promise.resolve({ path: split("api/v1/discussions/d/close") }),
    });
    assert.equal(bad.status, 404);
  } finally {
    globalThis.fetch = original;
  }
});

test("AC-M40-12: a cited passage is composed as a sourced blockquote before the message (as the control plane does)", () => {
  assert.equal(
    composeMessage("Why?", [{ text: "a\nb", source: "r (pr-review-report)" }]),
    "> a\n> b\n>\n> — *r (pr-review-report)*\n\nWhy?",
  );
  assert.equal(composeMessage("plain", []), "plain");
});

test("AC-M40-13: after a new conversation the panel lists its proposals and every earlier one still pending", () => {
  const p = (id: string, conversation: number, state: DiscussionProposal["state"]) =>
    ({ id, conversation, state, artifactType: "t", artifact: "a", finding: { severity: "non-blocking", message: "m" } }) as DiscussionProposal;
  const shown = visibleProposals({ conversation: 1, proposals: [p("old-done", 0, "confirmed"), p("old-open", 0, "proposed"), p("new", 1, "discarded")] });
  assert.deepEqual(shown.map((x) => x.id), ["old-open", "new"]);
});

test("AC-M40-15: Enter sends, Shift+Enter and composition do not", () => {
  assert.ok(sendOnEnter({ key: "Enter", shiftKey: false }));
  assert.ok(!sendOnEnter({ key: "Enter", shiftKey: true }));
  assert.ok(!sendOnEnter({ key: "Enter", shiftKey: false, isComposing: true }));
  assert.ok(!sendOnEnter({ key: "a", shiftKey: false }));
});

test("AC-C39-8: a resume marker in the record is a session-resumed note in the thread, never a new conversation", async () => {
  const { threadOf, resumedNote } = await import("../../src/lib/discussion");
  const thread = threadOf([
    { seq: 1, role: "user", content: "q" },
    { seq: 2, role: "assistant", content: "a" },
    { seq: 3, role: "resumed", source: "observed", content: JSON.stringify({ launch: 2, replayed: 2, omitted: 1, previousCommit: "aaa", commit: "bbb" }) },
    { seq: 0, role: "history-unavailable", source: "observed", content: "the earlier turns could not be read: x" },
  ]);
  assert.deepEqual(thread.map((t) => t.kind), ["user", "assistant", "resumed", "history-unavailable"]);
  const note = thread[2];
  assert.ok(note?.kind === "resumed");
  assert.equal(resumedNote(note), "Session resumed — the agent was given the 2 earlier messages of this conversation (1 oldest left out). The code moved from aaa to bbb.");
});
