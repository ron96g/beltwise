// Browser acceptance tests for M26 — readable artifacts (ADR-0137).

import { expect, test } from "./fixtures";

// AC-M26-3: a pr-review-report renders its verdict, reasoning and findings by file (with locations, general findings
// apart and the suggestion as code), and no raw JSON is visible until the Raw JSON toggle opens it.
test("AC-M26-3: a pr-review-report renders readably, with a Raw JSON toggle", async ({ page }) => {
  await page.goto("/items/render-item");
  const report = page.locator("[data-action-required] [data-pr-review-report]");
  await expect(report.locator("[data-verdict]")).toHaveText("partially-accepted");
  await expect(report.getByText("Spectre listeners")).toBeVisible();
  await expect(report.getByText("Fix the consumer edge")).toBeVisible();
  const file = report.locator('[data-finding-file="controlplane-api/internal/files/controller.go"]');
  await expect(file.locator("[data-finding]")).toHaveCount(2);
  await expect(file).toContainText("line 51-52");
  await expect(file).toContainText("line 80 (base)");
  await expect(file).toContainText("if err != nil { return err }");
  await expect(report.locator("[data-general-findings]")).toContainText("AC-10..AC-13 have no test");
  // No raw JSON by default.
  const panel = page.locator("[data-action-required]");
  await expect(panel.getByText('"verdict"')).toHaveCount(0);
  await expect(panel.locator("[data-raw-json]")).toHaveCount(0);

  const card = panel.locator('[data-structured-artifact="pr-review-report"]');
  // A long report is a preview until "Read full" (ADR-0209 §1).
  await panel.getByRole("button", { name: /^Read full pr-review-report/ }).click();
  await card.getByRole("button", { name: "Raw JSON" }).click();
  await expect(card.locator("[data-raw-json]")).toContainText('"verdict": "partially-accepted"');
  await card.getByRole("button", { name: "Hide raw JSON" }).click();
  await expect(card.locator("[data-raw-json]")).toHaveCount(0);
});

// AC-M26-4: a JSON artifact with no dedicated renderer renders through its schema (titles, enum badge, a table for an
// array of objects), here and in the run inspector.
test("AC-M26-4: a generic JSON artifact renders via its schema everywhere", async ({ page }) => {
  await page.goto("/items/render-item");
  await page.locator("[data-action-required] [data-review-tab='implementation-plan']").click();
  const plan = page.locator('[data-action-required] [data-structured-artifact="implementation-plan"]');
  await expect(plan.getByText("Plan goal")).toBeVisible();
  await expect(plan.getByText("Ship listeners")).toBeVisible();
  await expect(plan.getByText("Risk level:")).toBeVisible();
  await expect(plan.locator(".mantine-Badge-root", { hasText: "medium" })).toBeVisible();
  await expect(plan.getByRole("columnheader", { name: "Unit" })).toBeVisible();
  await expect(plan.getByRole("cell", { name: "Resolvers" })).toBeVisible();
  await expect(plan.getByText('"goal"')).toHaveCount(0);

  await page.locator("[data-action-required]").getByText("produced by render-item-analyze-review-change-r1").first().click();
  const inspector = page.getByRole("dialog");
  await expect(inspector.locator("[data-pr-review-report] [data-verdict]")).toHaveText("partially-accepted");
  await expect(inspector.getByRole("columnheader", { name: "Unit" })).toBeVisible();
});

// AC-M26-5: inline feedback still works on a rendered (schema-driven) JSON artifact: the selected passage is the
// rendered text, and the note is posted and shown.
test("AC-M26-5: inline feedback works on a rendered JSON artifact", async ({ page }) => {
  await page.goto("/items/plan-item");
  const artifact = page.locator("[data-artifact-feedback]");
  await expect(artifact.locator("[data-plan-view]")).toBeVisible();
  await expect(artifact.getByText('"risks"')).toHaveCount(0);
  await page.evaluate(() => {
    const root = document.querySelector("[data-artifact-feedback] [data-plan-view]");
    const walker = document.createTreeWalker(root!, NodeFilter.SHOW_TEXT);
    let node = walker.nextNode() as Text | null;
    while (node && node.data.trim().length < 6) node = walker.nextNode() as Text | null;
    const range = document.createRange();
    range.setStart(node!, 0);
    range.setEnd(node!, Math.min(node!.data.length, 20));
    window.getSelection()?.removeAllRanges();
    window.getSelection()?.addRange(range);
  });
  await page.locator("[data-annotatable]").dispatchEvent("mouseup");
  await expect(page.locator("[data-feedback-quote]")).toBeVisible();
  await page.getByLabel("Your note").fill("Rendered view note.");
  await page.getByRole("button", { name: "Add note" }).click();
  await expect(page.locator("[data-feedback-note]").filter({ hasText: "Rendered view note." })).toBeVisible();
});
