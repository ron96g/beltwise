// Browser acceptance tests for M37 — the factory addresses review feedback on its pull request (ADR-0161).

import { expect, test } from "./fixtures";

// AC-M37-8: the item shows its pull request (link and state), and the feedback-plan under review renders as a document
// through the renderer registry (schema-driven), not raw JSON.
test("AC-M37-8: the item shows its pull request and the feedback-plan reads as a document", async ({ page }) => {
  await page.goto("/items/pr-feedback-item");
  const pr = page.locator("[data-pull-request]");
  await expect(pr).toHaveText("PR #7");
  await expect(pr).toHaveAttribute("href", "https://github.example/acme/app/pull/7");
  await expect(page.locator("[data-pr-state=open]")).toBeVisible();

  const plan = page.locator('[data-action-required] [data-structured-artifact="feedback-plan"]');
  await expect(plan.getByText("Fix the loop; decline the rename.")).toBeVisible();
  await expect(plan.getByRole("cell", { name: "use < in main.go" })).toBeVisible();
  await expect(plan.getByText("decline", { exact: true })).toBeVisible();
  await expect(plan.getByText('"decision"')).toHaveCount(0);
});
