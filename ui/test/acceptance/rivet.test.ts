// Unit-level acceptance tests for M31 — Rivet's page context, read-tool registry and action catalog (ADR-0142).

import assert from "node:assert/strict";
import { test } from "node:test";

import { ACTION_TOOLS, confirmAction } from "../../src/lib/rivet/actions";
import { contextNote, pageContextFromLocation, sanitizePageContext, withPageViewer } from "../../src/lib/rivet/context";
import { MAX_RESULT_CHARS, artifactText, readTools, runReadTool } from "../../src/lib/rivet/read-tools";
import { chatTools, explainError } from "../../src/app/api/chat/route";

const DETAIL = {
  item: { name: "pr-887", title: "PR", phase: "Running", stage: "analyze", revision: "bbe4e71aaa", upstream: { revision: "9d0cb19bbb" }, outdated: true },
  runs: [{ name: "r1", stage: "analyze", step: "s", phase: "Succeeded", exportRef: "cand123" }],
  workspaces: [{ name: "ws", repository: "repo", phase: "Ready", baseCommit: "bbe4e71aaa" }],
  approvals: [{ name: "ap", phase: "Pending", stage: "review" }],
  clarifications: [],
  checks: [],
  outbox: [],
  artifacts: [{ name: "a1", stage: "analyze", type: "pr-review-report", format: "json", content: '{"verdict":"approve","findings":[{"path":"a.go"}]}' }],
};

// AC-M31-9: the page context is derived from the route and selection, sanitized (untrusted, bounded) and becomes a
// system note naming the active item.
test("AC-M31-9: the page context becomes a bounded system note", () => {
  const ctx = pageContextFromLocation("/items/pr-887", "?stage=analyze", "x".repeat(900));
  assert.equal(ctx.item, "pr-887");
  assert.equal(ctx.stage, "analyze");
  assert.equal(ctx.selection?.length, 500);
  assert.deepEqual(sanitizePageContext({ item: "a", evil: 1, run: 5 }), { item: "a" });
  assert.match(contextNote(ctx), /active work item: pr-887/);
  assert.match(contextNote({}), /No page context/);
});

// AC-M31-10: the read-tool registry serves every ADR-0142 §3 read; get_item names each commit; results are bounded and
// an artifact reads as Markdown.
test("AC-M31-10: the read tools are registered, name the commits and are bounded", async () => {
  const names = readTools().map((t) => t.name).sort();
  assert.deepEqual(names, ["get_artifact", "get_item", "get_open_actions", "get_resource", "get_run", "get_transcript", "list_items", "list_kinds", "list_resources"]);
  const get = async () => DETAIL;
  const item = (await runReadTool("get_item", { name: "pr-887" }, { get })) as { code: Record<string, unknown>; openActions: { approvals: unknown[] } };
  assert.deepEqual(item.code, { pinnedRevision: "bbe4e71aaa", upstreamRevision: "9d0cb19bbb", outdated: true,
    workspaces: [{ name: "ws", repository: "repo", baseCommit: "bbe4e71aaa", phase: "Ready" }], candidateCommit: "cand123" });
  assert.equal(item.openActions.approvals.length, 1);
  const big = (await runReadTool("list_kinds", {}, { get: async () => "y".repeat(MAX_RESULT_CHARS * 2) })) as { truncated: boolean };
  assert.equal(big.truncated, true);
  assert.match(artifactText(DETAIL.artifacts[0] as never), /\*\*verdict\*\*: approve/);
  assert.deepEqual(await runReadTool("get_item", {}, { get: async () => { throw new Error("GET -> 404"); } }), { error: "GET -> 404" });
});

// AC-M31-11: every console write route has an action tool, and Confirm posts exactly its route marked via rivet.
test("AC-M31-11: the action catalog covers every write route and confirm posts it via rivet", async () => {
  const paths = ACTION_TOOLS.map((t) => t.request({ item: "i", source: "s", clarification: "c", approval: "a", title: "t" }).path);
  for (const p of ["/api/v1/workitems/i/restart", "/api/v1/sources/s/sync", "/api/v1/workitems", "/api/v1/workitems/i/refresh",
    "/api/v1/workitems/i/rebase", "/api/v1/workitems/i/feedback/submit",
    "/api/v1/clarifications/c/answers", "/api/v1/approvals/a/decision"]) assert.ok(paths.includes(p), p);
  const calls: { url: string; init: RequestInit }[] = [];
  const fake = (async (url: string, init: RequestInit) => {
    calls.push({ url, init });
    return new Response('{"id":"r"}', { status: 202 });
  }) as typeof fetch;
  await confirmAction("restart_item", { item: "i", stage: "plan", step: "x" }, fake);
  assert.equal(calls[0]!.url, "/api/ui/api/v1/workitems/i/restart");
  assert.equal((calls[0]!.init.headers as Record<string, string>)["x-factory-via"], "rivet");
  assert.deepEqual(JSON.parse(String(calls[0]!.init.body)), { stage: "plan", step: "x" });
  const bad = (async () => new Response("unknown stage", { status: 400 })) as unknown as typeof fetch;
  await assert.rejects(confirmAction("restart_item", { item: "i" }, bad), /unknown stage/);
});

// AC-M31-12: a failed turn is explained (proxy unreachable, a model mapping missing, a 4xx with its message).
test("AC-M31-12: chat errors are explained", () => {
  assert.match(explainError(new Error("fetch failed")), /model proxy is unreachable/);
  assert.match(explainError({ statusCode: 404, responseBody: "no ModelProvider maps tier fast", message: "x" }, "tier:fast"), /tier mapping/);
  assert.match(explainError({ statusCode: 403, responseBody: "token expired", message: "x" }), /403: token expired/);
});

// AC-M45-12: the page context carries the server-derived signed-in user (subject, email, display name, raw IdP groups
// for display and mapped internal roles for gate-approver matching) in the prompt note and from get_page_context; a
// client-supplied viewer is ignored; loopback mode has no viewer.
test("AC-M45-12: page context and get_page_context carry the server-derived signed-in user", async () => {
  const raw = pageContextFromLocation("/items/pr-887", "?stage=review");
  assert.equal(raw.viewer, undefined);
  // A client cannot spoof the signed-in user through the untrusted page context.
  assert.deepEqual(sanitizePageContext({ ...raw, viewer: { subject: "mallory", roles: ["tech-lead"], groups: ["admin"] } }), raw);

  const principal = {
    subject: "alice",
    email: "alice@example.com",
    displayName: "Alice",
    groups: ["sso-tech-leads"],
    roles: ["tech-lead"],
  };
  const ctx = withPageViewer(raw, principal);
  assert.deepEqual(ctx.viewer, principal);
  const note = contextNote(ctx);
  assert.match(note, /signed-in user: Alice/);
  assert.match(note, /subject: alice/);
  assert.match(note, /email: alice@example\.com/);
  assert.match(note, /roles: tech-lead/);
  assert.match(note, /groups: sso-tech-leads/);
  assert.match(note, /their roles match a gate's approver roles/);
  assert.match(note, /authority is still enforced server-side/);
  // A viewer with no mapped roles says so; the raw groups never stand in for roles.
  const noRoles = contextNote(withPageViewer(raw, { subject: "bob", groups: ["sso-tech-leads"], roles: [] }));
  assert.match(noRoles, /roles: none/);
  assert.match(noRoles, /groups: sso-tech-leads/);

  const tools = chatTools(ctx);
  const page = await (tools.get_page_context as unknown as { execute: (i: unknown, o: unknown) => Promise<unknown> }).execute(
    {},
    { toolCallId: "t", messages: [] },
  );
  assert.deepEqual(page, ctx);

  // Loopback unauthenticated mode: no session, so no viewer and the note says so.
  assert.equal(withPageViewer(raw, null).viewer, undefined);
  assert.match(contextNote(raw), /signed-in user: none \(loopback unauthenticated mode/);
});
