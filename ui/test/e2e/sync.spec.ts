// Browser acceptance test for the console's Sync button (M23, ADR-0131). It proves AC-M23-2: the items page shows a Sync
// menu listing the syncable sources (the `manual`/`internal` origins excluded), and clicking one posts through the
// console's write seam and shows a notification with the result.

import { expect, test } from "./fixtures";

// AC-M23-2: the Sync menu lists the syncable sources and clicking one triggers a sync and reports its result.
test("AC-M23-2: the Sync menu lists the syncable sources and reports the sync result", async ({ page }) => {
  await page.goto("/");

  await page.getByRole("button", { name: "Sync" }).click();

  // The syncable sources: the github and jira sources, but not the `manual` origin.
  await expect(page.getByRole("menuitem", { name: /github/ })).toBeVisible();
  await expect(page.getByRole("menuitem", { name: /jira-main/ })).toBeVisible();
  await expect(page.getByRole("menuitem", { name: /manual/ })).toHaveCount(0);

  // Clicking a source posts through the write seam and shows the result.
  await page.getByRole("menuitem", { name: /github/ }).click();
  await expect(page.getByText("github: 2 new, 1 updated")).toBeVisible();
});
