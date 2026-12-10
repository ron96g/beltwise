// Browser acceptance tests for M29 — select to give feedback or ask (ADR-0140).

import type { Page } from "@playwright/test";

import { expect, test } from "./fixtures";

const STUB = "http://127.0.0.1:3199";

/** selectIn selects the first passage of at least `min` characters inside `root` and fires the mouseup the layer reads. */
async function selectIn(page: Page, root: string, min = 8) {
  await page.evaluate(
    ({ root, min }) => {
      const el = document.querySelector(root);
      if (!el) throw new Error(`no ${root}`);
      const walker = document.createTreeWalker(el, NodeFilter.SHOW_TEXT);
      let node = walker.nextNode() as Text | null;
      while (node && node.data.trim().length < min) node = walker.nextNode() as Text | null;
      if (!node) throw new Error("no text to select");
      const start = node.data.indexOf(node.data.trim());
      const range = document.createRange();
      range.setStart(node, start);
      range.setEnd(node, Math.min(node.data.length, start + 24));
      window.getSelection()?.removeAllRanges();
      window.getSelection()?.addRange(range);
      el.closest("[data-annotatable]")?.dispatchEvent(new MouseEvent("mouseup", { bubbles: true }));
    },
    { root, min },
  );
}

const draftHighlights = (page: Page) =>
  page.evaluate(() => (CSS as unknown as { highlights?: Map<string, Set<Range>> }).highlights?.get("factory-feedback-draft")?.size ?? 0);

// AC-M29-6: selecting a passage of a Markdown artifact opens the popover; Feedback creates a draft that is highlighted
// on the passage and counted in the feedback bar; the bar says what Submit will do, and Submit posts after a confirm.
test("AC-M29-6: select → feedback draft → highlight and bar → submit with the preview", async ({ page, request }) => {
  await page.goto("/items/feedback-item");
  await page.locator("[data-action-required] [data-review-tab='research-notes']").click();
  await selectIn(page, '[data-action-required] [data-review-artifact="research-notes"] .sf-markdown', 12);
  const popover = page.locator("[data-selection-popover]");
  await expect(popover).toBeVisible();
  await expect(popover.locator("[data-feedback-quote]")).toContainText("The listener edge");
  await popover.getByLabel("Your note").fill("Say which edge: consumer or provider.");
  await popover.getByRole("button", { name: "Add note" }).click();

  const bar = page.locator("[data-feedback-bar]");
  await expect(bar.locator("[data-feedback-count]")).toHaveText("1 draft note");
  await expect(bar.locator("[data-feedback-plan]")).toHaveText("Submit will reject gate review-verdict and send the item back to analyze.");
  await expect.poll(() => draftHighlights(page)).toBeGreaterThan(0);

  await bar.getByRole("button", { name: "Submit feedback" }).click();
  const dialog = page.getByRole("dialog", { name: "Submit your feedback?" });
  await expect(dialog.locator("[data-feedback-plan-confirm]")).toHaveText("Submit will reject gate review-verdict and send the item back to analyze.");
  const posted = page.waitForRequest((r) => r.method() === "POST" && r.url().endsWith("/workitems/feedback-item/feedback/submit"));
  await dialog.getByRole("button", { name: "Confirm and submit" }).click();
  await posted;
  await expect(page.getByText("rejected through feedback, back to analyze", { exact: true })).toBeVisible();
  await expect(page.locator("[data-feedback-bar]")).toHaveCount(0);
  const log = await (await request.get(`${STUB}/__test/decisions`)).json();
  expect(log).toContainEqual({ feedbackSubmit: "feedback-item", action: "reject", stage: "analyze" });
});

// AC-M29-7: the popover works on the rendered JSON views (the review report and the plan); Ask posts the question with
// the passage quoted to the producing run's agent, shows the answer, and the run inspector lists it in "Ask this agent".
test("AC-M29-7: select in the review and plan renderers; Ask answers and is threaded under the run", async ({ page, request }) => {
  await page.goto("/items/render-item-2");
  await page.locator("[data-action-required] [data-review-tab='implementation-plan']").click();
  await selectIn(page, "[data-action-required] [data-plan-view]");
  await expect(page.locator("[data-selection-popover]")).toBeVisible();
  await page.locator("[data-selection-popover]").getByRole("button", { name: "Cancel" }).click();
  await expect(page.locator("[data-selection-popover]")).toHaveCount(0);

  await page.locator("[data-action-required] [data-review-tab='pr-review-report']").click();
  await selectIn(page, "[data-action-required] [data-pr-review-report] [data-finding]");
  const popover = page.locator("[data-selection-popover]");
  await expect(popover).toBeVisible();
  await popover.getByText("Ask (read-only)").click();
  await popover.getByRole("textbox").fill("Why is this blocking?");
  const posted = page.waitForRequest((r) => r.method() === "POST" && r.url().endsWith("/api/explain"));
  await popover.getByRole("button", { name: /^Ask(?! in discussion)/ }).click();
  const body = (await posted).postDataJSON();
  expect(body).toMatchObject({ workItem: "render-item-2", run: "render-item-analyze-review-change-r1", question: "Why is this blocking?" });
  expect(body.quote).toBeTruthy();
  await expect(popover.locator("[data-ask-answer]")).toHaveText("The agent explains: Why is this blocking?");
  // Asking changed nothing: no draft, no submission.
  await expect(page.locator("[data-feedback-bar]")).toHaveCount(0);
  const log = await (await request.get(`${STUB}/__test/decisions`)).json();
  expect(log.some((e: { feedbackSubmit?: string }) => e.feedbackSubmit === "render-item-2")).toBe(false);

  await popover.getByRole("button", { name: "Close" }).click();
  await page.locator("[data-action-required]").getByText("produced by render-item-analyze-review-change-r1").first().click();
  const thread = page.getByRole("dialog").locator("[data-ask-thread]");
  await expect(thread).toContainText("Why is this blocking?");
  await expect(thread).toContainText("The agent explains: Why is this blocking?");
});

// AC-M29-8: drafts are reviewed in the bar's drawer, where a draft can be edited and deleted.
test("AC-M29-8: draft notes are edited and deleted in the drawer", async ({ page }) => {
  await page.goto("/items/render-item-2");
  await page.locator("[data-action-required] [data-review-tab='implementation-plan']").click();
  await selectIn(page, "[data-action-required] [data-plan-view]");
  const popover = page.locator("[data-selection-popover]");
  await popover.getByLabel("Your note").fill("First draft.");
  await popover.getByRole("button", { name: "Add note" }).click();
  const bar = page.locator("[data-feedback-bar]");
  await expect(bar.locator("[data-feedback-count]")).toHaveText("1 draft note");
  await expect(bar.locator("[data-feedback-plan]")).toContainText("Submit will");

  await bar.getByRole("button", { name: "Review drafts" }).click();
  const drawer = page.locator("[data-feedback-drafts]");
  const draft = drawer.locator("[data-draft]").first();
  await draft.getByRole("button", { name: "Edit" }).click();
  await draft.getByLabel("Your note").fill("Edited draft.");
  await draft.getByRole("button", { name: "Save" }).click();
  await expect(drawer.getByText("Edited draft.")).toBeVisible();
  await drawer.locator("[data-draft]").first().getByRole("button", { name: "Delete" }).click();
  await expect(page.locator("[data-feedback-bar]")).toHaveCount(0);
});

// AC-M29-9: the plan stage's tabs and a stage card's details are selectable too (each tab for its own artifact).
test("AC-M29-9: selecting text in the plan stage's tabs opens the popover", async ({ page }) => {
  await page.goto("/items/plan-decide-item-2");
  const tabs = page.locator("[data-plan-tabs]");
  await expect(tabs).toBeVisible();
  await selectIn(page, "[data-plan-tabs] [data-decisions-tab]", 12);
  await expect(page.locator("[data-selection-popover]")).toBeVisible();
  await page.locator("[data-selection-popover]").getByRole("button", { name: "Cancel" }).click();
  await tabs.getByRole("tab", { name: "Spec" }).click();
  await selectIn(page, "[data-plan-tabs] [role=tabpanel][id$=panel-spec] [data-annotatable]", 12);
  await expect(page.locator("[data-selection-popover]")).toBeVisible();
});
