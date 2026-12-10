// Browser acceptance tests for M40 — discuss a work item with a live agent (ADR-0191).

import { expect, test } from "./fixtures";

const STUB = "http://127.0.0.1:3199";

// AC-M40-10: Discuss opens a non-modal, resizable panel that survives tab switches; an answer streams in and renders
// Markdown and Mermaid; a tool call is a collapsible part naming the file read; a proposal card's Add to review confirms.
test("AC-M40-10: the Discuss panel streams an evidenced answer and confirms a proposed finding", async ({ page, request }) => {
  await page.goto("/items/render-item");
  await page.locator("[data-discuss-button]").click();
  const panel = page.locator("[data-discussion-panel]");
  await expect(panel).toBeVisible();
  await expect(panel.locator("[data-discussion-phase]")).toHaveText("Ready");

  // Non-modal: the page behind stays usable — switching a tab keeps the panel open.
  await page.getByRole("tab", { name: /Activity/ }).click();
  await expect(page).toHaveURL(/tab=activity/);
  await expect(panel).toBeVisible();

  // Resizable: dragging the left edge widens it.
  const before = (await panel.boundingBox())!.width;
  const handle = (await panel.locator("[data-discussion-resize]").boundingBox())!;
  await page.mouse.move(handle.x + 4, handle.y + 200);
  await page.mouse.down();
  await page.mouse.move(handle.x - 96, handle.y + 200, { steps: 5 });
  await page.mouse.up();
  expect((await panel.boundingBox())!.width).toBeGreaterThan(before + 50);

  await panel.locator("[data-discussion-input]").fill("Check foo.go line 67 and put it in the review");
  await panel.locator("[data-discussion-send]").click();
  const assistant = panel.locator("[data-thread-assistant]").last();
  await expect(assistant.locator("strong")).toHaveText("returns early");
  await expect(assistant.locator("svg").first()).toBeVisible({ timeout: 15_000 });
  const tool = panel.locator("[data-tool-part=read]").first();
  await expect(tool).toContainText("read foo.go (60–69)");
  await tool.locator("summary").click();
  await expect(tool).toContainText('"filePath": "foo.go"');

  const card = panel.locator("[data-proposal]").first();
  await expect(card).toHaveAttribute("data-proposal-state", "proposed");
  await card.getByLabel("Finding message").fill("The early return at line 67 skips the eviction.");
  await card.locator("[data-proposal-confirm]").click();
  await expect(card).toHaveAttribute("data-proposal-state", "confirmed");
  await expect(card).toContainText("added to review");
  const decisions = await (await request.get(`${STUB}/__test/discussion-decisions`)).json();
  expect(decisions.at(-1)).toMatchObject({ action: "confirmed", finding: { message: "The early return at line 67 skips the eviction." } });

  // Close and reload: the panel's open state persists per item.
  await page.reload();
  await expect(page.locator("[data-discussion-panel]")).toBeVisible();
  await page.getByRole("button", { name: "Close discussion" }).click();
  await expect(page.locator("[data-discussion-panel]")).toHaveCount(0);
});
