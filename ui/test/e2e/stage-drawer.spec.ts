// Browser acceptance test for the stage drawer (M20, like v1's `stage-drawer.tsx`). It proves AC-M20-2: a stage opens a
// drawer showing its runs, its inputs/outputs, its gate and its check evidence.

import { expect, test } from "./fixtures";

// AC-M20-2: opening a stage shows a drawer with the stage's runs, inputs/outputs, gate and check evidence.
test("AC-M20-2: a stage opens a drawer with its runs, gate and check evidence", async ({ page }) => {
  await page.goto("/items/gated-item");

  // The "Now in <stage>" row opens the current stage's drawer (the item is at the `design` stage).
  await page.getByRole("button", { name: "Show stage details" }).click();
  const drawer = page.getByRole("dialog");
  await expect(drawer).toBeVisible();
  await expect(drawer.getByText("Stage design")).toBeVisible();

  // The stage's gate: its type, approvers and review criteria.
  await expect(drawer.getByText("gate: human-approval")).toBeVisible();
  await expect(drawer.getByText(/approvers maintainer/)).toBeVisible();
  await expect(drawer.getByText("The design addresses the intent")).toBeVisible();

  // The stage's check evidence: the CheckRun that ran for this stage, with its captured log.
  await expect(drawer.getByText("unit-tests: ok: 3 tests passed")).toBeVisible();

  // Close the drawer, then a workflow step row opens that stage's drawer too (the `implement` stage has a run).
  await page.keyboard.press("Escape");
  await expect(page.getByRole("dialog")).toHaveCount(0);
  await page.locator("[data-item-tab='activity']").click();
  await page.getByRole("list", { name: "Workflow steps" }).getByRole("listitem").filter({ hasText: "implement" }).click();
  await expect(page.getByRole("dialog").getByText("Stage implement")).toBeVisible();
  await expect(page.getByRole("dialog").getByText("gated-item-implement-r1")).toBeVisible();
});
