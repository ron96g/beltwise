// Browser acceptance tests for the items list and the dashboard (ADR-0109, ADR-0106). Each test names the criterion it
// proves: AC-M7-1 (the items table with badges, evidence, empty state and search), AC-M6-3 (the dashboard renders the
// list, the item detail and the transcript from the API), AC-M10-2 (search then open an item shows its workflow steps).

import { expect, test } from "./fixtures";

// AC-M7-1: the items list renders every item with a phase badge and its evidence, shows an explicit empty state, and
// narrows to matching items when a search term is applied.
test("AC-M7-1: the items table shows phase badges and evidence and the search narrows the rows", async ({ page }) => {
  await page.goto("/");

  // Every item, with its phase badge and its evidence.
  await expect(page.getByText("30 of 30 items")).toBeVisible();
  await expect(page.getByRole("link", { name: "Demo item (runs to Done)" })).toBeVisible();
  await expect(page.getByRole("link", { name: "Gated item (waits for approval)" })).toBeVisible();
  const table = page.getByRole("table");
  await expect(table.getByText("Done", { exact: true }).first()).toBeVisible();
  await expect(table.getByText("AwaitingApproval", { exact: true }).first()).toBeVisible();
  await expect(table.locator("[data-evidence-chip][title=\"unit-tests: pass (evidence gated-item-design-r1)\"]")).toHaveText("unit-tests: pass");
  await expect(table.getByText("No check yet").first()).toBeVisible();

  // A search term narrows the list to matching items and the count updates.
  const search = page.getByRole("searchbox", { name: "Search items" });
  await search.fill("gated");
  await expect(page.getByText("1 of 30 items")).toBeVisible();
  await expect(page.getByRole("link", { name: "Gated item (waits for approval)" })).toBeVisible();
  await expect(page.getByRole("link", { name: "Demo item (runs to Done)" })).toHaveCount(0);

  // A term that matches nothing shows an explicit empty state.
  await search.fill("zzz");
  await expect(page.getByText("No items match")).toBeVisible();
});

// AC-M23-3: the items table shows each item's workflow (from the API's item summary), `—` when absent, so the console
// lists the workflow beside the stage (M23, ADR-0131).
test("AC-M23-3: the items table shows each item's workflow", async ({ page }) => {
  await page.goto("/");
  const table = page.getByRole("table");
  await expect(table.getByRole("columnheader", { name: "Workflow" })).toBeVisible();
  // The workflow of a stubbed item, and the `factory-plan` workflow of another.
  await expect(table.getByText("factory", { exact: true }).first()).toBeVisible();
  await expect(table.getByText("factory-plan", { exact: true })).toBeVisible();
});

// AC-M6-3: the dashboard renders the items list, the item detail (phase, stage, evidence) and the transcript viewer
// from the API data.
test("AC-M6-3: the dashboard renders the items list, the item detail and the transcript", async ({ page }) => {
  await page.goto("/");
  await expect(page.getByRole("link", { name: "Gated item (waits for approval)" })).toBeVisible();

  await page.getByRole("link", { name: "Gated item (waits for approval)" }).click();

  // The item detail: its phase in the header.
  await expect(page.getByRole("heading", { name: "Gated item (waits for approval)" })).toBeVisible();
  await expect(page.getByText("Awaiting approval").first()).toBeVisible();

  // The evidence and the transcript viewer live behind the details disclosure (the phase view is the centrepiece).
  await page.locator("[data-item-tab='activity']").click();
  await expect(page.getByText("unit-tests: pass (evidence gated-item-design-r1)")).toBeVisible();
  await expect(page.getByRole("region", { name: "Observed (factory)" })).toBeVisible();
  await expect(page.getByRole("region", { name: "Reported (runtime)" })).toBeVisible();
});

// AC-M10-2: in the browser, the items-list search narrows the list and opening an item shows its workflow steps.
test("AC-M10-2: searching then opening an item navigates to its detail with the workflow steps visible", async ({
  page,
}) => {
  await page.goto("/");

  await page.getByRole("searchbox", { name: "Search items" }).fill("gated");
  await expect(page.getByText("1 of 30 items")).toBeVisible();
  await page.getByRole("link", { name: "Gated item (waits for approval)" }).click();

  await expect(page).toHaveURL(/\/items\/gated-item$/);
  await expect(page.getByRole("heading", { name: "Gated item (waits for approval)" })).toBeVisible();

  await page.locator("[data-item-tab='activity']").click();
  await expect(page.getByText("Workflow steps")).toBeVisible();
  await expect(page.getByRole("listitem", { name: "classify: done" })).toBeVisible();
  await expect(page.getByRole("listitem", { name: "design: active" })).toBeVisible();
});
