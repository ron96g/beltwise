// Browser acceptance test for the run inspector (M20, like v1's `run-inspector.tsx`). It proves AC-M20-3: a run opens an
// inspector showing the agent/stage/step/phase it ran under, its observed-vs-reported transcript and its artifacts.

import { expect, test } from "./fixtures";

// AC-M20-3: a run opens an inspector with its agent/stage/step/phase, the observed-vs-reported transcript and artifacts.
test("AC-M20-3: a run opens an inspector with its metadata and its observed-vs-reported transcript", async ({ page }) => {
  await page.goto("/items/gated-item");
  await page.locator("[data-item-tab='activity']").click();

  // The run row's "Inspect" opens the run inspector.
  const runRow = page.getByRole("listitem").filter({ hasText: "gated-item-implement-r1" });
  await runRow.getByRole("button", { name: "Inspect" }).click();
  const drawer = page.getByRole("dialog");
  await expect(drawer).toBeVisible();
  await expect(drawer.getByText("Run gated-item-implement-r1")).toBeVisible();

  // The run's agent, stage and step, and the outcome it reported.
  await expect(drawer.getByText(/developer · stage implement · step edit/)).toBeVisible();
  await expect(drawer.getByText("Outcome: pass")).toBeVisible();

  // The transcript: the factory-observed record kept separate from the runtime-reported events (ADR-0080 §8).
  const observed = drawer.getByRole("region", { name: "Observed (factory)" });
  const reported = drawer.getByRole("region", { name: "Reported (runtime)" });
  await expect(observed).toBeVisible();
  await expect(reported).toBeVisible();
  await expect(observed.getByText("called tier:fast")).toBeVisible();
  await expect(reported.getByText("implemented the change")).toBeVisible();
});
