// Browser acceptance tests for C12 — answered decisions stay decided (ADR-0149).

import { expect, test } from "./fixtures";

// AC-C12-5: the DecisionsView shows a Decided section (the question, the human's choice or "other" note, who, where the
// plan applies it) above the Open decisions; an older open sheet that still lists a decided decision asks only the
// open ones; the progress line counts decided vs open.
test("AC-C12-5: decided decisions are shown as decided and never asked again", async ({ page }) => {
  await page.goto("/items/decided-item");
  const sheet = page.locator("[data-action-required] [data-decisions-view]");
  const decided = sheet.locator("[data-decided=D1]");
  await expect(decided).toContainText("Which namespaces does the cache cover?");
  await expect(decided.locator("[data-decided-answer]")).toHaveText("Other: use the migration job");
  await expect(decided).toContainText("decided by console (unauthenticated)");
  await expect(sheet.locator("[data-open-decisions-title]")).toBeVisible();
  await expect(sheet.getByText("Roll out behind a flag?")).toBeVisible();
  await expect(sheet.locator("[data-decisions-progress]")).toContainText("1 of 2 decided");
  // D1 is not answerable again: only D5's radio group is offered.
  await expect(sheet.getByRole("radio", { name: "per-namespace" })).toHaveCount(0);
  await expect(sheet.getByRole("radio", { name: "flag" }).first()).toBeVisible();
  // The plan's own view shows where the decision is applied.
  await page.getByRole("tab", { name: /inception/i }).click();
  await expect(page.locator("[data-plan-view] [data-decided=D1]").first()).toContainText("applied in spec AC4 and unit U3");
});
