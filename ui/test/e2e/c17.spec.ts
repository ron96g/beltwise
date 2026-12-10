// Browser acceptance tests for C17 — scoped checks (ADR-0155).

import { expect, test } from "./fixtures";

// AC-C17-5: a scoped check shows its module scope — in the Now strip while it runs and as a chip on the check
// ("changed · spectre"; "not applicable" with its reason for a check nothing it builds touched).
test("AC-C17-5: the scope of a scoped check is shown", async ({ page }) => {
  await page.goto("/items/now-item");
  await expect(page.locator("[data-now-line='now-item-build']")).toContainText("check controlplane/build · changed [spectre]");
  const chips = page.locator("[data-scope-chip]");
  await expect(page.locator("[data-scope-chip='changed']").first()).toHaveText("changed · spectre");
  await expect(page.locator("[data-scope-chip='none']").first()).toHaveText("not applicable");
  expect(await chips.count()).toBeGreaterThan(0);
});
