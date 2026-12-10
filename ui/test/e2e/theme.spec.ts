// Browser acceptance tests for the high-contrast neon theme (M22, ADR-0130 §4). It proves AC-M22-6 (the default scheme
// is dark, the primary is neon cyan and the semantic tones map onto the neon palette) and AC-M22-7 (light is a
// high-contrast variant; both schemes render legibly with no console errors — the auto `consoleErrors` fixture asserts
// that). It also captures screenshots of the items page and an item detail in both schemes.

import { expect, test } from "./fixtures";
import type { Page } from "@playwright/test";

/** setScheme flips the console to the wanted colour scheme through the header toggle. */
async function setScheme(page: Page, scheme: "dark" | "light"): Promise<void> {
  const html = page.locator("html");
  if ((await html.getAttribute("data-mantine-color-scheme")) === scheme) {
    return;
  }
  await page.getByRole("button", { name: scheme === "dark" ? "Switch to dark" : "Switch to light" }).click();
  await expect(html).toHaveAttribute("data-mantine-color-scheme", scheme);
}

// AC-M22-6: the default scheme is dark and the theme is high-contrast neon (the primary is neon cyan, the semantic tones
// map onto the neon palette, and the active nav link is lit).
test("AC-M22-6: the default scheme is dark and the theme is high-contrast neon", async ({ page }) => {
  await page.goto("/");
  const html = page.locator("html");
  await expect(html).toHaveAttribute("data-mantine-color-scheme", "dark");

  // The neon tuples are registered and the primary resolves to neon cyan; the dark palette is near-black with crisp text.
  const vars = await page.evaluate(() => {
    const cs = getComputedStyle(document.documentElement);
    return {
      primary: cs.getPropertyValue("--mantine-primary-color-filled").trim(),
      cyan5: cs.getPropertyValue("--mantine-color-cyan-5").trim(),
      lime5: cs.getPropertyValue("--mantine-color-lime-5").trim(),
      body: cs.getPropertyValue("--mantine-color-body").trim(),
      text: cs.getPropertyValue("--mantine-color-text").trim(),
    };
  });
  expect(vars.primary).toBe("#00f0ff");
  expect(vars.cyan5).toBe("#00f0ff");
  expect(vars.lime5).toBe("#39ff14");
  expect(vars.body).toBe("#0a0a12"); // a near-black surface
  expect(vars.text).toBe("#f2f4ff"); // crisp light text

  // A primary button uses the neon cyan.
  const newItem = page.getByRole("button", { name: "New item" });
  await expect(newItem).toBeVisible();
  expect(await newItem.evaluate((el) => getComputedStyle(el).backgroundColor)).toBe("rgb(0, 240, 255)");

  // A success status badge uses the neon lime (green-dominant), not a default grey.
  const done = page.locator(".mantine-Badge-root").filter({ hasText: /^Done$/ }).first();
  await expect(done).toBeVisible();
  const rgb = (await done.evaluate((el) => getComputedStyle(el).backgroundColor)).match(/\d+/g)!.map(Number);
  const [r, g, b] = [rgb[0] ?? 0, rgb[1] ?? 0, rgb[2] ?? 0];
  expect(g).toBeGreaterThan(r);
  expect(g).toBeGreaterThan(b);

  // The active nav link is lit with a glow.
  const active = page.locator(".mantine-NavLink-root[data-active]").first();
  await expect(active).toBeVisible();
  expect(await active.evaluate((el) => getComputedStyle(el).boxShadow)).not.toBe("none");
});

// AC-M22-7: light is a high-contrast variant too, and both schemes render the items page and an item detail legibly.
test("AC-M22-7: the light scheme is a high-contrast variant and both schemes render", async ({ page }) => {
  await page.goto("/");
  await expect(page.getByRole("heading", { name: "Work items" })).toBeVisible();
  await page.screenshot({ path: "/tmp/opencode/m22-items-dark.png", fullPage: true });

  await setScheme(page, "light");
  await expect(page.getByRole("heading", { name: "Work items" })).toBeVisible();
  // In light the primary is a darker cyan that passes contrast on white.
  const primary = await page.evaluate(() =>
    getComputedStyle(document.documentElement).getPropertyValue("--mantine-primary-color-filled").trim(),
  );
  expect(primary).toBe("#0093a0");
  await page.screenshot({ path: "/tmp/opencode/m22-items-light.png", fullPage: true });

  // The item detail renders in both schemes.
  await page.goto("/items/gated-item");
  await expect(page.getByRole("heading", { name: "Gated item (waits for approval)" })).toBeVisible();
  await page.screenshot({ path: "/tmp/opencode/m22-item-detail-light.png", fullPage: true });

  await setScheme(page, "dark");
  await expect(page.getByRole("heading", { name: "Gated item (waits for approval)" })).toBeVisible();
  await page.screenshot({ path: "/tmp/opencode/m22-item-detail-dark.png", fullPage: true });
});
