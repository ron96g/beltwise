// Browser acceptance tests for the board's recency order (C38, ADR-0212), against the hermetic stub UI API (ADR-0109).
// Registry: acceptance/criteria.yaml (AC-C38-2..4; AC-C38-1 is a Go test).

import { expect, test } from "./fixtures";

test.describe.configure({ mode: "serial" });

const STUB = "http://127.0.0.1:3199";
const names = (page: import("@playwright/test").Page, id: string) =>
  page.locator(`[data-board-column="${id}"] [data-board-entry]`).evaluateAll((els) => els.map((e) => e.getAttribute("data-board-entry")));

test("AC-C38-2: by default each column lists the most recently updated items first and entries say 'updated … ago'", async ({ page, request }) => {
  await request.post(`${STUB}/__test/board-move?reset=1`);
  await page.goto("/board");
  await expect(page.getByRole("combobox", { name: "Sort" })).toHaveValue("Recently updated");
  expect(await names(page, "blocked")).toEqual(["board-blocked", "board-failed"]);
  const time = page.locator('[data-board-entry="board-blocked"] [data-entry-time]');
  await expect(time).toHaveText(/^updated .* ago$/);
  await expect(time).toHaveAttribute("title", /^created /);
});

test("AC-C38-3: the sort select switches to Newest (created), kept in ?sort= across a reload", async ({ page }) => {
  await page.goto("/board");
  await page.getByRole("combobox", { name: "Sort" }).click();
  await page.getByRole("option", { name: "Newest" }).click();
  await expect(page).toHaveURL(/\/board\?sort=created$/);
  expect(await names(page, "blocked")).toEqual(["board-failed", "board-blocked"]);
  await expect(page.locator('[data-board-entry="board-failed"] [data-entry-time]')).not.toHaveText(/^updated/);
  await page.reload();
  await expect(page.getByRole("combobox", { name: "Sort" })).toHaveValue("Newest");
  expect(await names(page, "blocked")).toEqual(["board-failed", "board-blocked"]);
});

test("AC-C38-4: a live change re-sorts: an item whose status just changed moves to the top of its new column", async ({ page, request }) => {
  await request.post(`${STUB}/__test/board-move?reset=1`);
  await page.goto("/board");
  await expect(page.getByRole("button", { name: "Live" })).toBeVisible();
  await expect(page.locator('[data-board-column="queued"] [data-board-entry="board-move"]')).toBeVisible();
  await page.evaluate(() => ((window as unknown as { __noReload: boolean }).__noReload = true));
  await request.post(`${STUB}/__test/board-move`);
  await expect(page.locator('[data-board-column="running"] [data-board-entry="board-move"]')).toBeVisible();
  await expect(page.locator('[data-board-column="running"] [data-board-entry]').first()).toHaveAttribute("data-board-entry", "board-move");
  expect(await page.evaluate(() => (window as unknown as { __noReload?: boolean }).__noReload)).toBe(true);
  await request.post(`${STUB}/__test/board-move?reset=1`);
});
