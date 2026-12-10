// Browser acceptance tests for C15 — no human stop per Unit; manual obligations go to code review and the PR (ADR-0153).

import { expect, test } from "./fixtures";

// AC-C15-6 (and AC-C11-6, restated by ADR-0153): a Unit's change is summarised without code — "3 files · +24 −8" with the paths — on the Unit row and as an
// aggregate on the implement stage card; no per-Unit review is offered in Action required (a stale one is superseded).
test("AC-C15-6: change summaries, and no per-Unit review", async ({ page }) => {
  await page.goto("/items/unit-change-item");
  await expect(page.locator("[data-action-required]")).toHaveCount(0);
  await page.locator("[data-item-tab='implementation']").click();
  const unitRow = page.getByRole("row", { name: /U1 Scope the cache/ });
  await expect(unitRow.locator("[data-change-summary]")).toHaveText("3 files · +24 −8");
  await expect(unitRow.locator("[data-change-summary]")).toHaveAttribute("data-change-paths", "admin/config.go,config/manager/manager.yaml,docs/ops.md");
  await page.locator("[data-item-tab='overview']").click();
  await page.getByRole("tab", { name: /construction/i }).click();
  await expect(page.locator("[data-stage-cards] [data-change-summary]").first()).toHaveText("3 files · +24 −8");
  // No source code is shown anywhere: the paths only.
  await expect(page.locator("body")).not.toContainText("func ");
});
