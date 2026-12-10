// Browser acceptance test for the console's polish (M20, ADR-0108 §1, ADR-0106). It proves AC-M20-8: the item detail
// reads well — Mantine Card surfaces, colour-coded phase/status badges, explicit empty states — and reads in both the
// light and the dark colour scheme.

import { expect, test } from "./fixtures";

// AC-M20-8: the item detail uses consistent Mantine surfaces, colour-coded badges and explicit empty states, and reads
// in both colour schemes.
test("AC-M20-8: the item detail reads well in light and dark, with surfaces, badges and empty states", async ({ page }) => {
  await page.goto("/items/phase-item");

  // Mantine Card surfaces carry the phase artifact and the panels.
  await expect(page.locator("#phase-artifact-panel")).toBeVisible();
  await page.locator("[data-item-tab='implementation']").click();
  await expect(page.locator('[data-panel="verification"] .mantine-Card-root').first()).toBeVisible();
  await page.locator("[data-item-tab='overview']").click();

  // The phase/status badges are Mantine badges (colour-coded), not bare text.
  await expect(page.locator(".mantine-Badge-root").first()).toBeVisible();

  // A phase that produced nothing shows an explicit empty state.
  await page.getByRole("tab", { name: "ship: upcoming" }).click();
  await expect(page.locator('[data-empty="true"]')).toBeVisible();

  // The default scheme is dark (ADR-0130 §4): the detail renders with the scheme applied on first paint.
  await expect(page.locator("html")).toHaveAttribute("data-mantine-color-scheme", "dark");
  await expect(page.getByRole("heading", { name: "Phase item (multi-phase)" })).toBeVisible();
  await expect(page.locator('[data-panel="verification"]')).toHaveCount(1);
  await expect(page.locator('[data-panel="item-metrics"]')).toHaveCount(1);

  // It reads in the light scheme too.
  await page.getByRole("button", { name: "Switch to light" }).click();
  await expect(page.locator("html")).toHaveAttribute("data-mantine-color-scheme", "light");
  await page.locator("[data-item-tab='implementation']").click();
  await expect(page.locator('[data-panel="verification"]')).toBeVisible();
});
