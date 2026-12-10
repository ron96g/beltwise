// Browser acceptance tests for the console shell (ADR-0109, ADR-0108). Each test names the criterion it proves:
// AC-M9-1 (app shell: side navbar + header status upper right + theme toggle), AC-M9-2 (light/dark toggle persists),
// AC-M10-1 (the page loads with no console errors), AC-M7-4 (the shell frames every page; the auto-refresh control).

import { expect, test } from "./fixtures";

// AC-M9-1: the console renders a Mantine AppShell with a side navbar of navigation links and a header showing the
// console's status in the upper right.
test("AC-M9-1: the console renders the app shell with a side navbar and the header status in the upper right", async ({
  page,
}) => {
  await page.goto("/");

  // The header (banner) holds the brand on the left and the status + theme toggle on the right.
  const banner = page.getByRole("banner");
  await expect(banner).toBeVisible();
  const brand = banner.getByText("Software Factory");
  await expect(brand).toBeVisible();
  const status = banner.locator("[data-live-state]");
  await expect(status).toHaveText("Live");
  await expect(status).toBeVisible();
  const toggle = banner.getByRole("button", { name: /Switch to (dark|light)/ });
  await expect(toggle).toBeVisible();

  // The status (and toggle) sit in the upper right: to the right of the brand, near the top of the viewport.
  const viewport = page.viewportSize()!;
  const brandBox = (await brand.boundingBox())!;
  const statusBox = (await status.boundingBox())!;
  const toggleBox = (await toggle.boundingBox())!;
  expect(statusBox.x).toBeGreaterThan(brandBox.x);
  expect(toggleBox.x).toBeGreaterThan(viewport.width / 2);
  expect(statusBox.y).toBeLessThan(viewport.height / 2);

  // The side navbar holds the console's navigation links.
  const nav = page.getByRole("navigation");
  await expect(nav).toBeVisible();
  await expect(nav.getByRole("link", { name: "Work items" })).toBeVisible();
});

// AC-M9-2: the console offers a light/dark colour-scheme toggle that persists across reloads and is applied on first
// paint.
test("AC-M9-2: the theme toggle flips the colour scheme and it persists across a reload", async ({ page }) => {
  await page.goto("/");
  const html = page.locator("html");

  // Since ADR-0130 §4 the default scheme is dark.
  await expect(html).toHaveAttribute("data-mantine-color-scheme", "dark");

  await page.getByRole("button", { name: "Switch to light" }).click();
  await expect(html).toHaveAttribute("data-mantine-color-scheme", "light");

  // The scheme is applied on first paint after a reload (cookie-persisted, ADR-0108 §3).
  await page.reload();
  await expect(html).toHaveAttribute("data-mantine-color-scheme", "light");

  await page.getByRole("button", { name: "Switch to dark" }).click();
  await expect(html).toHaveAttribute("data-mantine-color-scheme", "dark");
});

// AC-M10-1: the console's acceptance suite runs in a real browser against a stub UI API and the shell renders with no
// console errors.
test("AC-M10-1: the console loads with no console errors", async ({ page, consoleErrors }) => {
  await page.goto("/");
  await expect(page.getByRole("heading", { name: "Work items" })).toBeVisible();
  // Give the client-side probes (the health check, the page tools) time to run and report.
  await page.waitForTimeout(1500);
  expect(consoleErrors).toEqual([]);
});

// AC-M7-4: every page renders inside a consistent app shell (brand and navigation) and the items list and item detail
// refresh automatically without a manual reload.
test("AC-M7-4: every page renders inside the app shell and carries the live-updates control", async ({ page }) => {
  await page.goto("/");
  await expect(page.getByRole("banner").getByText("Software Factory")).toBeVisible();
  await expect(page.getByRole("navigation").getByRole("link", { name: "Work items" })).toBeVisible();
  await expect(page.getByRole("button", { name: /^(Live|Connecting…)$/ })).toHaveAttribute("aria-pressed", "true");

  // The item detail renders inside the same shell, with the same live-updates control.
  await page.goto("/items/gated-item");
  await expect(page.getByRole("banner").getByText("Software Factory")).toBeVisible();
  await expect(page.getByRole("navigation").getByRole("link", { name: "Work items" })).toBeVisible();
  await expect(page.getByRole("button", { name: /^(Live|Connecting…)$/ })).toHaveAttribute("aria-pressed", "true");
});
