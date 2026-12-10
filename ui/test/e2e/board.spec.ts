// Browser acceptance tests for the Kanban board (M43, ADR-0194), against the hermetic stub UI API (ADR-0109).
// Registry: acceptance/criteria.yaml (AC-M43-1..6; AC-M43-7 is a Go test).

import { expect, test } from "./fixtures";

test.describe.configure({ mode: "serial" });

const STUB = "http://127.0.0.1:3199";
const col = (page: import("@playwright/test").Page, id: string) => page.locator(`[data-board-column="${id}"]`);
const entryAt = (page: import("@playwright/test").Page, name: string) => page.locator(`[data-board-entry="${name}"]`);

test("AC-M43-1: the Board nav entry opens five fixed status columns with counts; Done is capped at 20", async ({ page, request }) => {
  await request.post(`${STUB}/__test/board-move?reset=1`);
  await page.goto("/");
  await page.getByRole("navigation").getByRole("link", { name: /^Board/ }).click();
  await expect(page).toHaveURL(/\/board$/);

  const titles = await page.locator("[data-board-column] h2").allTextContents();
  expect(titles).toEqual(["Queued", "Running", "Needs you", "Blocked / Failed", "Done"]);

  await expect(col(page, "queued").locator("[data-board-entry]")).toHaveCount(2);
  await expect(col(page, "queued").locator('[data-board-entry="board-move"]')).toBeVisible();
  await expect(col(page, "queued").locator('[data-board-entry="board-waiting"]')).toBeVisible();
  await expect(col(page, "running").locator('[data-board-entry="phase-item"]')).toBeVisible();
  await expect(col(page, "needs-you").locator('[data-board-entry="gated-item"]')).toBeVisible();
  await expect(col(page, "blocked").locator('[data-board-entry="board-blocked"]')).toBeVisible();
  await expect(col(page, "blocked").locator('[data-board-entry="board-failed"]')).toBeVisible();
  await expect(col(page, "done").locator('[data-board-entry="board-closed"]')).toBeVisible();
  await expect(col(page, "done").locator('[data-board-entry="board-done-01"]')).toHaveCount(0); // the least recently updated are cut (ADR-0212)

  // Every column shows its count; Done holds 22 items, shows 20 and links to the items list.
  await expect(col(page, "queued").locator("[data-column-count]")).toHaveText("2");
  await expect(col(page, "done").locator("[data-column-count]")).toHaveText("22");
  await expect(col(page, "done").locator("[data-board-entry]")).toHaveCount(20);
  const more = col(page, "done").locator("[data-done-more]");
  await expect(more).toHaveAttribute("href", "/");
});

test("AC-M43-2: an entry shows title, name, neutral phase label, stage, repository, time; attention badges carry the reason; Done is faded", async ({ page }) => {
  await page.goto("/board");
  const blocked = entryAt(page, "board-blocked");
  await expect(blocked.locator("[data-entry-title]")).toHaveText("Board blocked item");
  await expect(blocked.locator("[data-entry-name]")).toHaveText("board-blocked");
  await expect(blocked.locator("[data-entry-workflow-phase]")).toHaveText("construction");
  await expect(blocked.locator("[data-entry-meta]")).toHaveText("review-verdict · repo-b");
  await expect(blocked.locator("[data-entry-time]")).toHaveText(/ago$/);
  await expect(blocked.locator("[data-entry-state]")).toHaveText("Blocked");
  const reason = blocked.locator("[data-entry-reason]");
  await expect(reason).toHaveAttribute("title", "publication failed: the forge refused the review");
  expect(await reason.evaluate((el) => getComputedStyle(el).whiteSpace)).toBe("nowrap");

  await expect(entryAt(page, "board-failed").locator("[data-entry-state]")).toHaveText("Failed");
  await expect(entryAt(page, "gated-item").locator("[data-entry-state]")).toHaveText("Needs you");
  await expect(entryAt(page, "gated-item").locator("[data-entry-reason]")).toHaveText("waiting for a human decision");
  await expect(entryAt(page, "board-waiting").locator("[data-entry-state]")).toHaveText("Waiting");
  await expect(entryAt(page, "board-waiting").locator("[data-entry-reason]")).toHaveCount(0);
  // No workflowPhase → no badge; a Running entry has no state badge.
  await expect(entryAt(page, "board-failed").locator("[data-entry-workflow-phase]")).toHaveCount(0);
  await expect(entryAt(page, "phase-item").locator("[data-entry-state]")).toHaveCount(0);

  const demo = entryAt(page, "demo-item");
  await expect(demo).toHaveAttribute("data-faded", "true");
  expect(Number(await demo.evaluate((el) => getComputedStyle(el).opacity))).toBeLessThan(1);
  expect(await entryAt(page, "gated-item").evaluate((el) => getComputedStyle(el).opacity)).toBe("1");
});

test("AC-M43-3: borderless columns, entries as quiet cards; only Running entries have the flow line; reduced motion stops it", async ({ page }) => {
  await page.goto("/board");
  await expect(page.locator("[data-board-column] .mantine-Card-root, [data-board-column] .mantine-Paper-root")).toHaveCount(0);
  for (const id of ["queued", "running", "needs-you", "blocked", "done"]) {
    const box = await col(page, id).evaluate((el) => {
      const s = getComputedStyle(el);
      return { border: s.borderTopWidth, bg: s.backgroundColor, shadow: s.boxShadow };
    });
    expect(box).toEqual({ border: "0px", bg: "rgba(0, 0, 0, 0)", shadow: "none" });
  }
  const entry = (name: string) =>
    entryAt(page, name).evaluate((el) => {
      const s = getComputedStyle(el);
      const line = getComputedStyle(el, "::before");
      return {
        top: s.borderTopWidth, left: s.borderLeftWidth, right: s.borderRightWidth, bottom: s.borderBottomWidth,
        radius: s.borderTopLeftRadius, shadow: s.boxShadow, bg: s.backgroundColor,
        line: line.content, lineAnim: line.animationName, lineWidth: line.width,
      };
    });
  for (const name of ["phase-item", "gated-item", "board-waiting", "board-blocked", "demo-item"]) {
    const e = await entry(name);
    // A quiet card (ADR-0194 §3, amended): a hairline border all round, a small radius, a subtle surface.
    expect([e.top, e.left, e.right, e.bottom]).toEqual(["1px", "1px", "1px", "1px"]);
    expect(parseFloat(e.radius)).toBeGreaterThan(0);
    expect(parseFloat(e.radius)).toBeLessThanOrEqual(12);
    expect(e.bg).not.toBe("rgba(0, 0, 0, 0)");
  }
  const running = await entry("phase-item");
  expect(running.line).not.toBe("none");
  expect(running.lineAnim).not.toBe("none");
  expect(parseFloat(running.lineWidth)).toBeLessThanOrEqual(3);
  for (const name of ["gated-item", "board-waiting", "board-blocked", "demo-item"]) {
    expect((await entry(name)).line).toBe("none");
  }
  await expect(page.locator("[data-running]")).toHaveCount(await col(page, "running").locator("[data-board-entry]").count());

  await page.emulateMedia({ reducedMotion: "reduce" });
  const still = await entry("phase-item");
  expect(still.line).not.toBe("none"); // a static faint cyan line
  expect(still.lineAnim).toBe("none");
});

test("AC-M43-4: search and the Workflow/Repository selects narrow every column and the counts follow", async ({ page }) => {
  await page.goto("/board");
  const total = () => page.locator("[data-board-entry]");
  await page.getByRole("searchbox", { name: "Search items" }).fill("board failed");
  await expect(total()).toHaveCount(1);
  await expect(col(page, "blocked").locator("[data-column-count]")).toHaveText("1");
  await expect(col(page, "done").locator("[data-column-count]")).toHaveText("0");
  await page.getByRole("searchbox", { name: "Search items" }).fill("");

  await page.getByRole("combobox", { name: "Repository" }).click();
  await page.getByRole("option", { name: "repo-b" }).click();
  await expect(total()).toHaveCount(1);
  await expect(entryAt(page, "board-blocked")).toBeVisible();
  await expect(col(page, "blocked").locator("[data-column-count]")).toHaveText("1");
  await page.getByRole("combobox", { name: "Repository" }).click();
  await page.getByRole("option", { name: "All repositories" }).click();

  await page.getByRole("combobox", { name: "Workflow" }).click();
  await page.getByRole("option", { name: "factory-plan", exact: true }).click();
  await expect(entryAt(page, "plan-item")).toBeVisible();
  await expect(col(page, "needs-you").locator("[data-column-count]")).toHaveText("1");
  await expect(col(page, "done").locator("[data-column-count]")).toHaveText("0");
});

test("AC-M43-5: the board is read-only: entries are links, nothing is draggable, no write request", async ({ page, consoleErrors }) => {
  const writes: string[] = [];
  page.on("request", (req) => {
    if (req.method() !== "GET" && req.method() !== "HEAD") writes.push(`${req.method()} ${req.url()}`);
  });
  await page.goto("/board");
  const entries = page.locator("[data-board-entry]");
  await expect(entries.first()).toBeVisible();
  for (const c of await entries.all()) {
    expect(await c.evaluate((el) => el.tagName)).toBe("A");
    expect(await c.getAttribute("href")).toMatch(/^\/items\//);
  }
  await expect(page.locator("[data-board-column] [draggable='true']")).toHaveCount(0);
  await entryAt(page, "gated-item").click();
  await expect(page).toHaveURL(/\/items\/gated-item/);
  expect(writes).toEqual([]);
  // The shared auto fixture (fixtures.ts) also fails any test on a console error; asserted here explicitly too.
  expect(consoleErrors).toEqual([]);
});

test("AC-M43-6: a change notice moves an entry to its new column without a reload", async ({ page, request }) => {
  await request.post(`${STUB}/__test/board-move?reset=1`);
  await page.goto("/board");
  await expect(page.getByRole("button", { name: "Live" })).toBeVisible();
  await expect(col(page, "queued").locator('[data-board-entry="board-move"]')).toBeVisible();
  await page.evaluate(() => ((window as unknown as { __noReload: boolean }).__noReload = true));

  await request.post(`${STUB}/__test/board-move`);
  await expect(col(page, "running").locator('[data-board-entry="board-move"]')).toBeVisible();
  await expect(col(page, "queued").locator('[data-board-entry="board-move"]')).toHaveCount(0);
  await expect(entryAt(page, "board-move")).toHaveAttribute("data-running", "true");
  expect(await page.evaluate(() => (window as unknown as { __noReload?: boolean }).__noReload)).toBe(true);
  await request.post(`${STUB}/__test/board-move?reset=1`);
});

test("AC-M43-8: the header badge is the one live control: states, pause stops refresh, resume restores", async ({ page, request }) => {
  await request.post(`${STUB}/__test/board-move?reset=1`);
  const badge = page.getByRole("banner").locator("[data-live-state]");
  // No page has its own toggle: the only live control is the header badge.
  for (const path of ["/board", "/", "/items/gated-item", "/resources/workitems"]) {
    await page.goto(path);
    await expect(badge).toHaveAttribute("data-live-state", "live");
    await expect(page.getByRole("button", { name: /^(Live|Connecting…|Paused)$/ })).toHaveCount(1);
    await expect(page.getByRole("main").locator("[data-live-state]")).toHaveCount(0);
  }

  await page.goto("/board");
  const live = page.getByRole("button", { name: "Live" });
  await expect(live).toHaveAttribute("aria-pressed", "true");
  await live.click();
  const paused = page.getByRole("button", { name: "Paused" });
  await expect(paused).toHaveAttribute("aria-pressed", "false");

  // Paused survives a navigation in the session, and a change notice does not refresh the page.
  await page.reload();
  await expect(paused).toBeVisible();
  const refreshes: string[] = [];
  page.on("request", (req) => {
    if (req.headers()["rsc"] === "1" && new URL(req.url()).pathname === "/board") refreshes.push(req.url());
  });
  await request.post(`${STUB}/__test/board-move`);
  await page.waitForTimeout(1500);
  expect(refreshes).toEqual([]);
  await expect(col(page, "queued").locator('[data-board-entry="board-move"]')).toBeVisible();

  // Resuming reconnects; the next change moves the entry live.
  await paused.click();
  await expect(page.getByRole("button", { name: "Live" })).toBeVisible();
  await request.post(`${STUB}/__test/board-move?reset=1`);
  await request.post(`${STUB}/__test/board-move`);
  await expect(col(page, "running").locator('[data-board-entry="board-move"]')).toBeVisible();
  await request.post(`${STUB}/__test/board-move?reset=1`);
});

test("AC-M43-8: the header badge shows Offline when the UI API is unreachable", async ({ page }) => {
  await page.route("**/api/health", (route) => route.fulfill({ json: { online: false } }));
  await page.goto("/board");
  await expect(page.getByRole("banner").locator("[data-live-state]")).toHaveAttribute("data-live-state", "offline");
  await expect(page.getByRole("button", { name: "Offline" })).toBeVisible();
});
