// Browser acceptance tests for M39 — a readable item detail (ADR-0190).

import { expect, test } from "./fixtures";

test("AC-M39-1: the item detail's tabs are kept in ?tab= and survive a reload", async ({ page }) => {
  await page.goto("/items/m39-item");
  for (const tab of ["overview", "plan", "implementation", "activity"]) await expect(page.locator(`[data-item-tab='${tab}']`)).toBeVisible();
  await expect(page.locator("[data-item-tab='overview']")).toHaveAttribute("data-active", "true");
  await page.locator("[data-item-tab='implementation']").click();
  await expect(page).toHaveURL(/\?tab=implementation/);
  await page.reload();
  await expect(page.locator("[data-item-tab='implementation']")).toHaveAttribute("data-active", "true");
});

test("AC-M39-2: Plan & Design shows the approved plan and design while the item verifies", async ({ page }) => {
  await page.goto("/items/m39-item?tab=plan");
  await expect(page.locator("[data-plan-design-artifact='implementation-plan']")).toContainText("The approved plan");
  await expect(page.locator("[data-plan-design-artifact='domain-model']")).toContainText("The domain model");
  await expect(page.locator("[data-plan-design-artifact]")).toHaveCount(2);
});

test("AC-M39-3: checks show the newest attempt, earlier ones behind a toggle, without the sandbox header", async ({ page }) => {
  await page.goto("/items/m39-item?tab=implementation");
  const panel = page.locator("[data-tab-panel='implementation']");
  await expect(panel.locator("[data-check-row]")).toHaveCount(1);
  await expect(panel.locator("[data-check-row='m39-item-implement-u1-build-r3']")).toContainText("passed-not-applicable");
  await expect(panel).not.toContainText("=== sandbox");
  await panel.getByRole("button", { name: "Show 2 earlier attempts" }).click();
  await expect(panel.locator("[data-check-row]")).toHaveCount(3);
});
