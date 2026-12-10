// Browser acceptance tests for typed artifacts (ADR-0113, ADR-0109, ADR-0100). Each test names the criterion it proves:
// AC-M14-3 (the UI API exposes an item's artifacts and the phase view shows the selected phase's main artifact from
// them, with a clear empty state) and AC-M14-4 (the planner stage's schema-valid implementation-plan is the planning
// phase's artifact and the item is at the plan gate). They run against the hermetic stub UI API, whose `plan-item`
// pauses at the plan gate with an `implementation-plan` artifact in its planning phase.

import { expect, test } from "./fixtures";

// AC-M14-3: the phase view shows the selected phase's typed artifact from the item's artifacts (not the run summary),
// and a clear empty state for a phase that produced nothing.
test("AC-M14-3: the phase view shows a phase's typed artifact, not the run summary, with an empty state", async ({
  page,
}) => {
  await page.goto("/items/plan-item");

  // The planning phase is the item's current phase, so the view opens on it and shows its artifact.
  const planning = page.locator('[data-phase="planning"]');
  await expect(planning).toBeVisible();
  await expect(planning.getByText("implementation-plan · json")).toBeVisible();
  // A JSON artifact renders human-readably (ADR-0137): the plan through its dedicated renderer (ADR-0139), not raw JSON.
  await expect(planning.locator("[data-plan-view]")).toContainText("Implement the change.");

  // The phase's run summary is not the main artifact.
  await expect(page.getByText("Planner finished.")).toHaveCount(0);

  // A phase that has produced nothing shows an explicit empty state.
  await page.getByRole("tab", { name: "construction: upcoming" }).click();
  await expect(page.locator('[data-phase="construction"]').getByText("Nothing produced in this phase yet.")).toBeVisible();
});

// AC-M14-4: the planning phase shows the planner's schema-valid implementation-plan as its artifact and the item is at
// the plan approval gate.
test("AC-M14-4: the planning phase shows the plan artifact and the item is at the plan gate", async ({ page }) => {
  await page.goto("/items/plan-item");

  // The item pauses at the plan gate.
  await expect(page.getByText("Awaiting approval").first()).toBeVisible();
  await expect(page.getByText("waiting for a human decision")).toBeVisible();

  // The planning phase shows the plan artifact (an implementation-plan) as that phase's artifact.
  const planning = page.locator('[data-phase="planning"]');
  await expect(planning.getByText("implementation-plan · json")).toBeVisible();
  await expect(planning.locator("[data-plan-view]")).toContainText("How large should the change be?");
});
