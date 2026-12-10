// Browser acceptance tests for the item-detail panel layout (M20, ADR-0112 §3). Each test names the criterion it proves:
// AC-M20-1 (a capability-gated panel registry renders the planning, verification, checks, Units and metrics panels from
// the UI API, and only the panels whose capability the item has). They run against the hermetic stub UI API.

import { expect, test } from "./fixtures";

// AC-M20-1: the item detail is a panel layout — a capability-gated registry renders each core panel from the API, and
// only the panels whose capability the item actually has.
test("AC-M20-1: the panel registry renders the core panels the item has, from the API", async ({ page }) => {
  // The plan item has a plan artifact, a Units ledger and runs — but no checks: so Units and metrics render. There is no
  // Planning panel: the plan lives in the plan stage card and decisions are answered in Action required (ADR-0139 §4).
  // Units/verification/checks are on Implementation & checks, Metrics on Activity (ADR-0190 §1).
  await page.goto("/items/plan-item?tab=implementation");
  await expect(page.locator('[data-panel="planning"]')).toHaveCount(0);
  await expect(page.locator('[data-panel="unit-progress"]')).toBeVisible();
  await expect(page.locator('[data-panel="item-metrics"]')).toHaveCount(1);
  await expect(page.locator('[data-panel="checks"]')).toHaveCount(0);
  await expect(page.locator('[data-panel="verification"]')).toHaveCount(0);


  // The Units panel shows the ledger (each Unit, its state and its readiness checks).
  const units = page.locator('[data-panel="unit-progress"]');
  await expect(units.getByText("1 of 2 ready")).toBeVisible();
  await expect(units.getByText("Add the endpoint")).toBeVisible();
  await expect(units.getByText("Wire the UI")).toBeVisible();
  await expect(units.getByText("repo-a/unit-tests: pass")).toBeVisible();

  // The metrics panel shows the counts (folded by default, ADR-0139 §3).
  await page.locator("[data-item-tab='activity']").click();
  const metrics = page.locator('[data-panel="item-metrics"]');
  await metrics.getByRole("button", { name: "Expand Metrics" }).click();
  await expect(metrics.getByText("Total runs", { exact: true })).toBeVisible();
  await expect(metrics.getByText("Artifacts", { exact: true })).toBeVisible();

  // The gated item has checks and a verification stage — but no plan and no Units: the registry gates accordingly.
  await page.goto("/items/gated-item?tab=implementation");
  await expect(page.locator('[data-panel="checks"]')).toBeVisible();
  await expect(page.locator('[data-panel="verification"]')).toBeVisible();
  await expect(page.locator('[data-panel="planning"]')).toHaveCount(0);
  await expect(page.locator('[data-panel="unit-progress"]')).toHaveCount(0);
});
