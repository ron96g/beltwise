// Browser acceptance tests for M27 — restart from a step (ADR-0138).

import { expect, test } from "./fixtures";

const STUB = "http://127.0.0.1:3199";

// AC-M27-4: the Restart dialog offers the chosen stage's steps (default: from the first step) and posts {stage, step}.
test("AC-M27-4: the Restart dialog restarts at a chosen step", async ({ page }) => {
  await page.goto("/items/restart-step-item-2");
  await page.getByRole("button", { name: "Restart", exact: true }).click();
  const dialog = page.getByRole("dialog", { name: "Restart this item" });
  await dialog.getByRole("combobox", { name: "Restart from stage" }).click();
  await dialog.getByRole("option", { name: "implement" }).click();
  const stepBox = dialog.getByRole("combobox", { name: "Restart at step" });
  await expect(stepBox).toHaveValue("from the first step");
  await stepBox.click();
  await dialog.getByRole("option", { name: "test" }).click();
  await expect(dialog).toContainText("Steps before “test” keep their results");
  const posted = page.waitForRequest((r) => r.method() === "POST" && r.url().endsWith("/workitems/restart-step-item-2/restart"));
  await dialog.getByRole("button", { name: "Confirm restart" }).click();
  expect((await posted).postDataJSON()).toEqual({ stage: "implement", step: "test" });
  await expect(page.getByText("restarted at test", { exact: true })).toBeVisible();
});

// AC-M27-5: "Restart from here" on a step row of a stage card and in the run inspector posts {stage, step} after a
// confirm, and the view re-renders.
test("AC-M27-5: Restart from here on a step row and in the run inspector", async ({ page, request }) => {
  await page.goto("/items/restart-step-item");
  await page.getByRole("tab", { name: /^construction/ }).click();
  const implement = page.locator('[data-card="stage-implement"]');
  await implement.getByRole("button", { name: "Restart from step edit" }).click();
  await page.getByRole("dialog", { name: "Restart from step “edit”?" }).getByRole("button", { name: "Confirm restart" }).click();
  await expect(page.getByText("restarted at edit", { exact: true })).toBeVisible();

  await implement.getByRole("button", { name: "Inspect step test" }).click();
  const inspector = page.getByRole("dialog", { name: /Run restart-step-item|Run stage-item-implement-test-r2/ });
  await inspector.getByRole("button", { name: "Restart from step test" }).click();
  await page.getByRole("dialog", { name: "Restart from step “test”?" }).getByRole("button", { name: "Confirm restart" }).click();
  await expect(page.getByText("restarted at test", { exact: true })).toBeVisible();

  const posted = await (await request.get(`${STUB}/__test/decisions`)).json();
  expect(posted).toContainEqual({ restart: "restart-step-item", stage: "implement", step: "edit" });
  expect(posted).toContainEqual({ restart: "restart-step-item", stage: "implement", step: "test" });
});
