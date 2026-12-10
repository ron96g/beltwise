// Browser acceptance tests for M31 — Rivet, the in-site assistant (ADR-0142). The stub model is scripted
// (stub-api.mjs `rivetModel`): deterministic tool calls keyed on the question.

import { expect, test } from "./fixtures";

const STUB = "http://127.0.0.1:3199";

async function ask(page: import("@playwright/test").Page, text: string) {
  const panel = page.getByLabel("Assistant chat");
  if ((await panel.count()) === 0) await page.getByRole("button", { name: "Open assistant" }).click();
  await panel.getByPlaceholder("Ask Rivet…").fill(text);
  await panel.getByRole("button", { name: "Send" }).click();
  return panel;
}

// AC-M31-3: every turn carries the page context; on an item page Rivet answers "which commit" from get_item (the
// pinned revision and the upstream revision) without asking for the item's name, and the panel shows the name Rivet.
test("AC-M31-3: Rivet answers about the item on screen from the page context and get_item", async ({ page, request }) => {
  await page.goto("/items/rivet-item");
  const panel = await ask(page, "which commit is this work item working against?");
  await expect(panel.getByText("Rivet", { exact: true })).toBeVisible();
  await expect(panel.getByText("This item is pinned at bbe4e71; the pull request's latest is 9d0cb19.")).toBeVisible();
  const reqs = (await (await request.get(`${STUB}/__test/model-requests`)).json()) as { system: string; tools: string[] }[];
  // The stub is shared by parallel workers: pick this test's request.
  const last = reqs.find((r) => r.system.includes("active work item: rivet-item"))!;
  expect(last).toBeDefined();
  expect(last.system).toContain("You are Rivet (stub persona).");
  expect(last.system).toContain("active work item: rivet-item");
  expect(last.tools).toEqual(expect.arrayContaining(["get_item", "list_kinds", "get_page_context", "restart_item", "select_phase"]));
});

// AC-M31-4: a server read tool's result reaches the answer (list_kinds over the resource browser).
test("AC-M31-4: a read tool result reaches the answer", async ({ page }) => {
  await page.goto("/");
  const panel = await ask(page, "which kinds are there?");
  await expect(panel.getByText(/The console browses \d+ kinds\./)).toBeVisible();
});

// AC-M31-5: an action is a confirm card that sends nothing until Confirm, which posts exactly the shown route (marked
// via rivet); Cancel posts nothing.
test("AC-M31-5: an action card posts exactly its route on Confirm and nothing on Cancel", async ({ page, request }) => {
  const posts: { url: string; via: string | null; body: string | null }[] = [];
  page.on("request", (r) => {
    if (r.method() === "POST" && r.url().includes("/api/ui/")) posts.push({ url: r.url(), via: r.headers()["x-factory-via"] ?? null, body: r.postData() });
  });
  await page.goto("/items/stage-item");
  let panel = await ask(page, "restart this from design");
  const card = panel.locator("[data-action-card=restart_item]");
  await expect(card).toContainText("Restart stage-item from stage design");
  await expect(card).toContainText("POST /api/v1/workitems/stage-item/restart");
  await page.waitForTimeout(500);
  expect(posts).toEqual([]);
  await card.getByRole("button", { name: "Cancel" }).click();
  await expect(card.locator("[data-action-state]")).toHaveText("Cancelled — nothing was sent.");
  await expect(panel.getByText("Cancelled, nothing was sent.")).toBeVisible();
  expect(posts).toEqual([]);

  panel = await ask(page, "restart this from design, please");
  const second = panel.locator("[data-action-card=restart_item]").last();
  await second.getByRole("button", { name: "Confirm" }).click();
  await expect(second.locator("[data-action-state]")).toHaveText("Confirmed — done.");
  await expect(panel.getByText("Restarted.")).toBeVisible();
  expect(posts.map((p) => new URL(p.url).pathname)).toEqual(["/api/ui/api/v1/workitems/stage-item/restart"]);
  expect(posts[0]!.via).toBe("rivet");
  expect(JSON.parse(posts[0]!.body ?? "{}")).toEqual({ stage: "design" });
  const log = await (await request.get(`${STUB}/__test/decisions`)).json();
  expect(log).toContainEqual({ restart: "stage-item", stage: "design" });
});

// AC-M31-6: WebMCP carries the navigation tools (and they drive the item view) but never an action tool.
test("AC-M31-6: WebMCP has navigation tools and no write tools", async ({ page }) => {
  await page.goto("/items/stage-item");
  await expect.poll(() => page.evaluate(() => !!document.modelContext), { timeout: 10_000 }).toBe(true);
  const names = await page.evaluate(async () => (await document.modelContext!.getTools()).map((t) => t.name));
  expect(names).toEqual(expect.arrayContaining(["select_phase", "open_stage", "open_run", "scroll_to_action"]));
  for (const write of ["restart_item", "sync_source", "create_item", "refresh_item", "rereview_item", "add_feedback", "submit_feedback", "answer_clarification", "answer_decisions", "decide_approval"]) {
    expect(names).not.toContain(write);
  }
  await page.evaluate(async () => {
    const ctx = document.modelContext!;
    const tool = (await ctx.getTools()).find((t) => t.name === "open_stage")!;
    await ctx.executeTool(tool, { stage: "design" });
  });
  await expect(page.locator("[data-stage-drawer=design]")).toBeVisible();
});

// AC-M31-7: a failed turn shows the real reason in the thread, not a generic line.
test("AC-M31-7: a failed turn shows the real error", async ({ page }) => {
  await page.goto("/");
  const panel = await ask(page, "trigger the model mapping failure");
  await expect(panel.locator("[data-chat-error]")).toContainText("no ModelProvider maps tier fast");
  await expect(panel.locator("[data-chat-error]")).toContainText("tier mapping");
});

// AC-M31-8: assistant messages render as Markdown with the console's styling: a heading, a list, a table and a code
// block are elements (no raw `#`/`|`); an internal link stays in the console, an external one opens a new tab.
test("AC-M31-8: Rivet's replies render as Markdown", async ({ page }) => {
  await page.goto("/");
  const panel = await ask(page, "show markdown please");
  const md = panel.locator(".sf-chat-markdown").last();
  await expect(md.getByRole("heading", { name: "Summary" })).toBeVisible();
  await expect(md.locator("li")).toHaveCount(2);
  await expect(md.locator("table td").first()).toHaveText("plan");
  await expect(md.locator("pre code")).toContainText("const x = 1;");
  await expect(md).not.toContainText("## Summary");
  await expect(md).not.toContainText("|---|");
  await expect(md.getByRole("link", { name: "GitHub" })).toHaveAttribute("target", "_blank");
  await expect(md.getByRole("link", { name: "the items" })).not.toHaveAttribute("target", "_blank");
});
