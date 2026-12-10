// Browser acceptance tests for M30 — re-fetch an item's latest source state (ADR-0141).

import { expect, test } from "./fixtures";

const STUB = "http://127.0.0.1:3199";

// AC-M30-6: an outdated pull request item shows an "outdated" badge in the list, a header "Refresh from source" button
// with the last-checked time, and a banner (bbe4e71 → 9d0cb19, the update time, a compare link); Refresh posts; the
// "Re-review at latest" button asks for a confirm, posts the rebase and the view re-renders.
test("AC-M30-6: outdated banner, refresh from source, and re-review at latest", async ({ page, request }) => {
  await page.goto("/");
  await expect(page.getByRole("row", { name: /PR 887 \(outdated\)/ }).locator("[data-outdated-badge]")).toHaveText("outdated");

  await page.goto("/items/outdated-item");
  const banner = page.locator("[data-outdated-banner]");
  await expect(banner).toContainText("The pull request has new commits (bbe4e71 → 9d0cb19, updated 14:01)");
  await expect(banner.locator("[data-compare-link]")).toHaveAttribute(
    "href",
    "https://github.com/telekom/controlplane/compare/bbe4e71726144d191cb4ee1ab9cd09c4910ab7b9...9d0cb19aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
  );
  await expect(page.locator("[data-source-freshness] [data-last-checked]")).toContainText("checked");

  const refreshed = page.waitForRequest((r) => r.method() === "POST" && r.url().endsWith("/workitems/outdated-item/refresh"));
  await page.getByRole("button", { name: "Refresh from source" }).click();
  await refreshed;
  await expect(page.getByText("outdated-item: the source has a new revision (9d0cb19)")).toBeVisible();

  await banner.getByRole("button", { name: "Re-review at latest" }).click();
  const dialog = page.getByRole("dialog", { name: "Re-review at the latest revision?" });
  await expect(dialog).toContainText("is superseded and kept as history");
  const rebased = page.waitForRequest((r) => r.method() === "POST" && r.url().endsWith("/workitems/outdated-item/rebase"));
  await dialog.getByRole("button", { name: "Confirm re-review" }).click();
  await rebased;
  await expect(page.getByText("re-reviewing at the latest revision", { exact: true })).toBeVisible();
  await expect(page.locator("[data-outdated-banner]")).toHaveCount(0);
  const log = await (await request.get(`${STUB}/__test/decisions`)).json();
  expect(log).toContainEqual({ rebase: "outdated-item" });
});

// AC-C37-6: on a repository that opts in to the automatic re-review, the outdated banner says the factory re-reviews at
// the new head by itself; without the opt-in it does not.
test("AC-C37-6: the outdated banner announces the automatic re-review", async ({ page }) => {
  await page.goto("/items/auto-rebase-item");
  await expect(page.locator("[data-outdated-banner] [data-auto-rebase]")).toContainText(
    "The factory re-reviews at 9d0cb19 automatically",
  );
  await page.goto("/items/outdated-item");
  await expect(page.locator("[data-outdated-banner]")).toBeVisible();
  await expect(page.locator("[data-auto-rebase]")).toHaveCount(0);
});
