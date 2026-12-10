// Browser acceptance tests for the item detail (ADR-0109, ADR-0106, ADR-0108 §4, ADR-0112). Each test names the
// criterion it proves: AC-M7-2 (a panel per child kind with statuses and a run link), AC-M9-3 (the ordered workflow
// stages marked done/active/upcoming with the phase and stage). The child panels and the workflow steps now live behind
// the item view's Activity tab — the phase view is the centrepiece (ADR-0112 §1, ADR-0190) — so these tests select it first.

import { expect, test } from "./fixtures";

// AC-M7-2: the item detail renders a panel for each child kind (runs, checks, workspaces, approvals, clarifications,
// outbox), each child with its status, and a link per run to that run's transcript.
test("AC-M7-2: the item detail renders a panel per child kind with statuses and a transcript link per run", async ({
  page,
}) => {
  await page.goto("/items/gated-item");
  await page.locator("[data-item-tab='activity']").click();

  // A panel per child kind (scoped to the Activity tab; the navbar also has a "Checks" link).
  const details = page.locator("[data-tab-panel='activity']");
  for (const heading of ["Runs", "Checks", "Workspaces", "Approvals", "Clarifications", "Outbox"]) {
    await expect(details.getByText(heading, { exact: true })).toBeVisible();
  }

  // Each child shows its status.
  await expect(details.getByText("Succeeded").first()).toBeVisible();
  await expect(details.getByText("Ready").first()).toBeVisible();
  await expect(details.getByText("AwaitingApproval").first()).toBeVisible();
  await expect(details.getByText("Open").first()).toBeVisible();
  await expect(details.getByText("Delivered").first()).toBeVisible();

  // The meaningful fields.
  await expect(details.getByText("unit-tests").first()).toBeVisible();
  await expect(details.getByText("c0ffee12").first()).toBeVisible();
  await expect(details.getByText("Which repo should this target?")).toBeVisible();

  // A link per run to that run's transcript.
  const runLink = page.getByRole("link", { name: "gated-item-implement-r1", exact: true });
  await expect(runLink).toBeVisible();
  await expect(runLink).toHaveAttribute("href", "/items/gated-item?run=gated-item-implement-r1");
});

// AC-M9-3: the item detail renders the item's workflow stages in order, each marked done, active or upcoming, with the
// item's current phase and stage.
test("AC-M9-3: the item detail renders the ordered workflow stages marked done/active/upcoming", async ({ page }) => {
  await page.goto("/items/gated-item");

  // The item's current phase and stage are shown in the header / phase row.
  await expect(page.getByText("Awaiting approval").first()).toBeVisible();
  await expect(page.getByText("design").first()).toBeVisible();

  await page.locator("[data-item-tab='activity']").click();
  await expect(page.getByText("Workflow steps")).toBeVisible();

  // The stages render in order, each with its mark (the item's stage is `design`, phase AwaitingApproval). The steps
  // are a named list, each item carrying its state in its accessible name.
  const expected = [
    "classify: done",
    "triage: done",
    "design: active",
    "implement: upcoming",
    "code-review: upcoming",
    "finish: upcoming",
  ];
  const steps = page.getByRole("list", { name: "Workflow steps" }).getByRole("listitem");
  const marks = await steps.evaluateAll((items) => items.map((item) => item.getAttribute("aria-label")));
  expect(marks).toEqual(expected);
});
