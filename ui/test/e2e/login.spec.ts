// Browser acceptance tests for the login page (ADR-0192): AC-M42-1 (a full-viewport WebGL scene outside the app shell,
// whose intro runs stars → supernova → zoom → login), AC-M42-2 (the form pops up only after the zoom), AC-M42-3 (skip,
// and the gentle intro under reduced motion), AC-M42-4 (signing in is a stub that sends the credentials nowhere),
// AC-M42-5 (the background keeps moving behind the login). The auto `consoleErrors` fixture fails any test that logs a
// console error.

import type { Page } from "@playwright/test";

import { expect, test } from "./fixtures";

// Records every phase the scene shows, and whether the form was on screen in it, on every animation frame from the
// first paint, so a test can check the order after the fact.
async function recordPhases(page: Page) {
  await page.addInitScript(() => {
    const w = window as unknown as { __phases: string[] };
    w.__phases = [];
    const tick = () => {
      const scene = document.querySelector<HTMLElement>("[data-testid=login-scene]");
      if (scene?.dataset.phase) {
        const entry = `${scene.dataset.phase}:${document.querySelector("form[aria-label='Sign in']") ? "form" : "none"}`;
        if (w.__phases.at(-1) !== entry) w.__phases.push(entry);
      }
      requestAnimationFrame(tick);
    };
    requestAnimationFrame(tick);
  });
}

// One at a time: each test runs a WebGL scene, and parallel scenes starve the software renderer.
test.describe.configure({ mode: "default" });

const phases = (page: Page) => page.evaluate(() => (window as unknown as { __phases: string[] }).__phases);
const scene = (page: Page) => page.getByTestId("login-scene");
const form = (page: Page) => page.getByRole("form", { name: "Sign in" });

// The full intro is ~9 s of scene time (more on a slow software renderer), the gentle one ~11 s.
const INTRO = 45_000;

test("AC-M42-1: /login renders a full-viewport WebGL star field without the app shell, and the intro runs in order", async ({
  page,
}) => {
  test.setTimeout(60_000);
  await recordPhases(page);
  await page.goto("/login");

  await expect(scene(page)).toHaveAttribute("data-webgl", "on");
  await expect(scene(page)).toHaveAttribute("data-motion", "full");
  const canvas = scene(page).locator("canvas");
  await expect(canvas).toBeVisible();
  const box = (await canvas.boundingBox())!;
  const viewport = page.viewportSize()!;
  expect(box.width).toBe(viewport.width);
  expect(box.height).toBe(viewport.height);

  // The console's shell is not on this page.
  await expect(page.getByRole("banner")).toHaveCount(0);
  await expect(page.getByRole("navigation")).toHaveCount(0);
  await expect(page.getByRole("button", { name: /assistant/i })).toHaveCount(0);

  await expect(scene(page)).toHaveAttribute("data-phase", "login", { timeout: INTRO });
  const order = (await phases(page)).map((e) => e.split(":")[0]);
  expect(order.filter((p, i) => order.indexOf(p) === i)).toEqual(["stars", "supernova", "zoom", "login"]);
});

test("AC-M42-2: the sign-in form is hidden during the intro and pops up once the camera has zoomed in", async ({ page }) => {
  test.setTimeout(60_000);
  await recordPhases(page);
  await page.goto("/login");

  await expect(scene(page)).not.toHaveAttribute("data-phase", "login");
  await expect(form(page)).toHaveCount(0);

  await expect(form(page)).toBeVisible({ timeout: INTRO });
  await expect(scene(page)).toHaveAttribute("data-phase", "login");
  await expect(form(page).getByLabel("Email")).toBeVisible();
  await expect(form(page).getByLabel("Password", { exact: true })).toBeVisible();
  await expect(form(page).getByRole("button", { name: "Sign in" })).toBeVisible();

  const seen = await phases(page);
  expect(seen).toContain("zoom:none");
  expect(seen.filter((e) => e.endsWith(":form")).every((e) => e === "login:form")).toBe(true);
});

test("AC-M42-3: the intro can be skipped with the button or a key", async ({ page }) => {
  await page.goto("/login");
  await page.getByRole("button", { name: "Skip intro" }).click();
  await expect(form(page)).toBeVisible({ timeout: 3_000 });

  await page.reload();
  await expect(page.getByRole("button", { name: "Skip intro" })).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(form(page)).toBeVisible({ timeout: 3_000 });
});

test("AC-M42-3: under reduced motion the gentle intro plays the same phases before the form", async ({ page }) => {
  test.setTimeout(60_000);
  await page.emulateMedia({ reducedMotion: "reduce" });
  await recordPhases(page);
  await page.goto("/login");
  await expect(scene(page)).toHaveAttribute("data-motion", "gentle");
  await expect(form(page)).toHaveCount(0);
  await expect(form(page)).toBeVisible({ timeout: INTRO });
  const order = (await phases(page)).map((e) => e.split(":")[0]);
  expect(order.filter((p, i) => order.indexOf(p) === i)).toEqual(["stars", "supernova", "zoom", "login"]);
});

test("AC-M42-4: signing in checks nothing, sends the credentials nowhere and enters the console", async ({ page }) => {
  await page.goto("/login");
  await page.getByRole("button", { name: "Skip intro" }).click();
  await expect(form(page)).toBeVisible();

  const email = "astro-7f3a@example.com";
  const password = "nova-secret-91c2";
  const leaks: string[] = [];
  page.on("request", (r) => {
    const body = r.postData() ?? "";
    if ([email, password].some((s) => r.url().includes(encodeURIComponent(s)) || body.includes(s))) leaks.push(r.url());
  });

  await form(page).getByLabel("Email").fill(email);
  await form(page).getByLabel("Password", { exact: true }).fill(password);
  await form(page).getByRole("button", { name: "Sign in" }).click();

  await expect(page).toHaveURL(/\/$/);
  await expect(page.getByRole("banner").getByText("Software Factory")).toBeVisible();
  expect(leaks).toEqual([]);
});

test("AC-M42-5: once the login is up the scene keeps moving behind it", async ({ page }) => {
  await page.goto("/login");
  await page.getByRole("button", { name: "Skip intro" }).click();
  await expect(form(page)).toBeVisible();
  await page.waitForTimeout(3_500);
  // A strip left of the card, where the remnant and the stars are.
  const clip = { x: 40, y: 200, width: 360, height: 320 };
  const before = await page.screenshot({ clip });
  await page.waitForTimeout(2_500);
  const after = await page.screenshot({ clip });
  expect(before.equals(after)).toBe(false);
});
