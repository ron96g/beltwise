// Browser acceptance tests for the usable console (M24, ADR-0133): the Restart button, the phase → stages view,
// collapsible cards and live updates over SSE.

import { expect, test } from "./fixtures";

const STUB = "http://127.0.0.1:3199";

// AC-M24-7: the Restart button opens a stage selector (default: the first stage) and a confirm, and POSTs through the
// same-origin write seam.
test("AC-M24-7: Restart picks a stage, confirms and posts through the write seam", async ({ page }) => {
  await page.goto("/items/stage-item");
  await page.getByRole("button", { name: "Restart", exact: true }).click();
  const dialog = page.getByRole("dialog", { name: "Restart this item" });
  await expect(dialog).toBeVisible();
  await expect(dialog.getByRole("combobox", { name: "Restart from stage" })).toHaveValue("classify");

  await dialog.getByRole("combobox", { name: "Restart from stage" }).click();
  await dialog.getByRole("option", { name: "implement" }).click();

  const posted = page.waitForRequest(
    (req) => req.method() === "POST" && req.url().endsWith("/api/ui/api/v1/workitems/stage-item/restart"),
  );
  await dialog.getByRole("button", { name: "Confirm restart" }).click();
  const req = await posted;
  expect(req.postDataJSON()).toEqual({ stage: "implement" });
  await expect(page.getByText("stage-item: restarting from implement")).toBeVisible();
  await expect(dialog).toBeHidden();
});

// AC-M24-8: selecting a phase shows its stages as cards with state, gate and steps; a step opens the run inspector and
// the stage opens the stage drawer; the phase's main artifact stays.
test("AC-M24-8: a phase shows its stage cards; a step opens the run inspector, a stage the drawer", async ({ page }) => {
  await page.goto("/items/stage-item");
  await page.getByRole("tab", { name: /^construction/ }).click();

  const cards = page.locator("[data-stage-cards]");
  const design = cards.locator('[data-card="stage-design"]');
  const implement = cards.locator('[data-card="stage-implement"]');
  await expect(design.locator("[data-stage-state]")).toHaveText("done");
  await expect(design.locator("[data-gate]")).toHaveText("human-approval: Approved");
  await expect(implement.locator("[data-stage-state]")).toHaveText("active");
  await expect(implement.locator('[data-step="edit"]')).toContainText("Succeeded");
  await expect(implement.locator('[data-step="edit"]')).toContainText("outcome pass");
  await expect(implement.locator('[data-step="test"]')).toContainText("Running");
  // Only the selected phase's stages are cards.
  await expect(cards.locator('[data-card="stage-classify"]')).toHaveCount(0);
  // The phase's main artifact panel is still there.
  await expect(page.locator("#phase-artifact-panel")).toBeVisible();

  await implement.getByRole("button", { name: "Inspect step edit" }).click();
  const inspector = page.getByRole("dialog");
  await expect(inspector.getByText("Run stage-item-implement-edit-r2")).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(inspector).toBeHidden();

  await implement.getByRole("button", { name: "Open stage implement" }).click();
  await expect(page.getByRole("dialog").getByText("Stage implement")).toBeVisible();
});

// AC-M24-9: cards fold, completed stages are folded by default, the active one expanded, and the state persists.
test("AC-M24-9: fold state defaults by stage state and persists across a reload", async ({ page }) => {
  await page.goto("/items/stage-item");
  await page.getByRole("tab", { name: /^construction/ }).click();
  const design = page.locator('[data-card="stage-design"]');
  const implement = page.locator('[data-card="stage-implement"]');
  await expect(design).toHaveAttribute("data-open", "false");
  await expect(implement).toHaveAttribute("data-open", "true");

  await implement.getByRole("button", { name: "Fold stage implement" }).click();
  await design.getByRole("button", { name: "Expand stage design" }).click();
  await expect(implement).toHaveAttribute("data-open", "false");
  await expect(design).toHaveAttribute("data-open", "true");

  // An item-detail panel folds too.
  await page.locator("[data-item-tab='activity']").click();
  const runs = page.locator('[data-card="panel-runs"]');
  await runs.getByRole("button", { name: "Fold Runs" }).click();
  await expect(runs).toHaveAttribute("data-open", "false");

  await page.reload();
  await page.locator("[data-item-tab='overview']").click();
  await page.getByRole("tab", { name: /^construction/ }).click();
  await expect(page.locator('[data-card="stage-implement"]')).toHaveAttribute("data-open", "false");
  await expect(page.locator('[data-card="stage-design"]')).toHaveAttribute("data-open", "true");
  await page.locator("[data-item-tab='activity']").click();
  await expect(page.locator('[data-card="panel-runs"]')).toHaveAttribute("data-open", "false");
});

// AC-M24-10: the console follows the change stream through the server-side seam: no interval polling, and a change
// event re-renders the view.
test("AC-M24-10: a change event re-renders the item without polling", async ({ page, request }) => {
  const direct: string[] = [];
  const refreshes: string[] = [];
  page.on("request", (req) => {
    const url = req.url();
    if (url.startsWith(STUB)) direct.push(url);
    if (req.headers()["rsc"] === "1" && url.includes("/items/live-item")) refreshes.push(url);
  });
  await page.goto("/items/live-item");
  await expect(page.getByRole("button", { name: "Live" })).toBeVisible();
  const before = (await page.getByText(/^live message \d+$/).textContent()) ?? "";

  // No change for longer than the old 5s interval: nothing re-fetches.
  await page.waitForTimeout(6000);
  expect(refreshes).toEqual([]);

  const bumped = await (await request.post(`${STUB}/__test/bump`)).json();
  await expect(page.getByText(`live message ${bumped.counter}`)).toBeVisible();
  expect(`live message ${bumped.counter}`).not.toEqual(before);
  expect(refreshes.length).toBeGreaterThan(0);
  // The browser never reaches the control plane directly (ADR-0109 §3).
  expect(direct).toEqual([]);

  // Pausing shows the paused indicator.
  await page.getByRole("button", { name: "Live" }).click();
  await expect(page.getByRole("button", { name: "Paused" })).toBeVisible();
});

// AC-M24-13: the header shows the data-plane backend, `fake` as a warning with a tooltip, and the run inspector shows it.
test("AC-M24-13: the data-plane backend shows in the header and the run inspector", async ({ page }) => {
  await page.goto("/");
  const badge = page.getByRole("banner").locator("[data-data-plane]");
  await expect(badge).toHaveText("data plane: fake");
  await badge.hover();
  await expect(page.getByText("Fake data plane: no agent is ever executed — runs are simulated.")).toBeVisible();

  await page.goto("/items/stage-item");
  await page.getByRole("tab", { name: /^construction/ }).click();
  await page.locator('[data-card="stage-implement"]').getByRole("button", { name: "Inspect step edit" }).click();
  await expect(page.getByRole("dialog").locator('[data-data-plane="fake"]')).toBeVisible();
});

// AC-M24-14: a failed item shows its failure and each failed child with its reason at the top and on the stage card.
test("AC-M24-14: failures are shown prominently on the item and its stage card", async ({ page }) => {
  await page.goto("/items/failed-item");
  const top = page.locator("[data-failures]");
  await expect(top.locator("[data-item-failure]")).toContainText('no model provider maps "tier:coding"');
  // Failed children fold under the one banner (ADR-0190 §5).
  await top.locator("[data-related-failures]").click();
  await expect(top.locator('[data-failure="failed-item-design-r1"]')).toContainText('no model provider maps "tier:coding"');
  await expect(top.locator('[data-failure="failed-item-repo-a"]')).toContainText("could not fetch the base");

  await page.getByRole("tab", { name: /^construction/ }).click();
  const design = page.locator('[data-card="stage-design"]');
  await expect(design).toHaveAttribute("data-open", "true");
  await expect(design.locator("[data-stage-state]")).toHaveText("failed");
  await expect(design.locator('[data-failure="failed-item-design-r1"]')).toBeVisible();

  await design.getByRole("button", { name: "Inspect step design" }).click();
  await expect(page.getByRole("dialog").locator("[data-run-failure]")).toContainText("tier:coding");
});
