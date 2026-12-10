// Browser acceptance tests for a readable items list (ADR-0192). Registry: acceptance/criteria.yaml (AC-M41-1..4).

import { expect, test } from "./fixtures";

const LONG = /^verifying the change: mirror \/var\/lib\/factory/;

// AC-M41-1: one-line message, ellipsis, full text on hover.
test("AC-M41-1: a long message is one line with its first clause and the full text on hover", async ({ page }) => {
  await page.goto("/");
  const msg = page.locator("[data-item-row='phase-item'] [data-item-message]");
  await expect(msg).toHaveText("verifying the change");
  await expect(msg).toHaveAttribute("title", LONG);
  expect(await msg.evaluate((el) => getComputedStyle(el).whiteSpace)).toBe("nowrap");
  // Hover until hydration has attached the tooltip handlers.
  await expect(async () => {
    await page.mouse.move(0, 0);
    await msg.hover();
    await expect(page.getByRole("tooltip").filter({ hasText: "could not fetch refs/factory" })).toBeVisible({ timeout: 1000 });
  }).toPass();
});

// AC-M41-2: the phase badge is unclipped and the action indicator is a labelled icon.
test("AC-M41-2: phase badges are unclipped and Action required is a compact labelled icon", async ({ page }) => {
  await page.goto("/");
  const row = page.locator("[data-item-row='gated-item']");
  await expect(row.getByText("AwaitingApproval", { exact: true })).toBeVisible();
  const label = row.getByText("AwaitingApproval", { exact: true });
  expect(await label.evaluate((el) => el.scrollWidth <= el.clientWidth + 1)).toBe(true);
  const icon = row.locator("[data-action-required-badge]");
  await expect(icon).toHaveAttribute("aria-label", "Action required");
  expect((await icon.boundingBox())!.width).toBeLessThan(32);
});

// AC-M41-3: evidence is a compact chip with the detail on hover.
test("AC-M41-3: evidence is a coloured chip with the full evidence in a tooltip", async ({ page }) => {
  await page.goto("/");
  const chip = page.locator("[data-item-row='phase-item'] [data-evidence-chip]");
  await expect(chip).toHaveText("unit-tests: pass");
  await expect(chip).toHaveAttribute("title", "unit-tests: pass (evidence phase-item-verify-r1)");
  await expect(async () => {
    await page.mouse.move(0, 0);
    await chip.hover();
    await expect(page.getByRole("tooltip").filter({ hasText: "unit-tests: pass (evidence phase-item-verify-r1)" })).toBeVisible({ timeout: 1000 });
  }).toPass();
  await expect(page.locator("[data-item-row='demo-item'] [data-evidence-chip]")).toHaveText("No check yet");
});

// AC-M41-4: no wrapping in stage/workflow, title clamped, every row ≤ 64 px.
test("AC-M41-4: every row of the items list is at most 64 px tall", async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 800 });
  await page.goto("/");
  const rows = page.locator("tbody tr");
  await expect(rows).toHaveCount(30);
  for (const h of await rows.evaluateAll((els) => els.map((el) => el.getBoundingClientRect().height))) {
    expect(h).toBeLessThanOrEqual(64);
  }
  const title = page.locator("[data-item-row='phase-item'] [data-item-title]");
  await expect(title).toHaveAttribute("title", "Phase item (multi-phase)");
  expect(await title.evaluate((el) => getComputedStyle(el).webkitLineClamp)).toBe("2");
  const ws = await page.locator("[data-item-row='outdated-item'] td").nth(2).locator("p, div").first().evaluate((el) => getComputedStyle(el).whiteSpace);
  expect(ws).toBe("nowrap");
});
