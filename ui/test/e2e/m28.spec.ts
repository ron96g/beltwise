// Browser acceptance tests for M28 — planning decisions and a readable plan (ADR-0139).

import { expect, test } from "./fixtures";

// AC-M28-6: the DecisionSheet shows each decision with its rationale, the options as buttons with the recommended one
// marked, an "Other" option revealing a text field, the required marker and validation; submitting posts the
// structured answers after a confirm and the view re-renders with the planner re-running.
test("AC-M28-6: the DecisionSheet answers the plan's decisions", async ({ page }) => {
  await page.goto("/items/plan-decide-item");
  const sheet = page.locator("[data-action-required] [data-decision-sheet]");
  const d1 = sheet.locator('[data-decision="D1"]');
  await expect(d1.getByText("Which namespaces does the cache cover?")).toBeVisible();
  await d1.getByRole("button", { name: "Why" }).click();
  await expect(d1.locator("[data-rationale] strong", { hasText: "Least privilege" })).toBeVisible();
  await expect(d1.locator("[data-required]")).toBeVisible();
  await expect(d1.locator('[data-option="per-namespace"]').getByText("Recommended")).toBeVisible();
  // Optional decisions pre-select the recommendation; required ones do not.
  await expect(sheet.locator('[data-decision="D2"]').getByRole("radio", { name: "yes" })).toBeChecked();
  await expect(d1.getByRole("radio", { name: "per-namespace" })).not.toBeChecked();

  await sheet.getByRole("button", { name: "Submit decisions" }).click();
  await expect(d1.locator("[data-decision-error]")).toHaveText("This decision is required.");

  await d1.getByRole("radio", { name: "Other" }).check();
  await expect(d1.getByLabel("Your choice")).toBeVisible();
  await d1.getByLabel("Your choice").fill("per-namespace plus leader election");
  await sheet.getByRole("button", { name: "Submit decisions" }).click();
  const posted = page.waitForRequest((r) => r.method() === "POST" && r.url().endsWith("/clarifications/plan-decide-item-plan-decisions-r3/answers"));
  await page.getByRole("dialog").getByRole("button", { name: "Confirm decisions" }).click();
  expect((await posted).postDataJSON()).toEqual({
    answers: [
      { decisionId: "D1", choice: "other", note: "per-namespace plus leader election" },
      { decisionId: "D2", choice: "yes" },
    ],
  });
  await expect(page.getByText("the planner is re-running", { exact: true })).toBeVisible();
  await expect(page.locator("[data-decision-sheet]")).toHaveCount(0);
});

// AC-M28-7: Inception stage cards show a one-glance summary from their main artifact (classification badges, the
// triage decision, the plan's decision counts) with the full artifacts folded behind "Show details".
test("AC-M28-7: stage cards summarise their artifacts with the details folded", async ({ page }) => {
  await page.goto("/items/plan-decide-item");
  const classify = page.locator('[data-card="stage-classify"]');
  await expect(classify).toHaveAttribute("data-open", "false");
  await expect(classify.locator('[data-stage-summary="classification"]')).toContainText("bug");
  await expect(classify.locator('[data-stage-summary="classification"]')).toContainText("P1");
  const triage = page.locator('[data-card="stage-triage"]');
  await expect(triage.locator("[data-stage-summary]")).toContainText("accept");
  await expect(page.locator('[data-card="stage-plan"] [data-summary-decisions]')).toHaveText("decisions: 2 open / 0 answered");
  await expect(page.locator('[data-card="stage-triage"] [data-stage-details]')).toHaveCount(0);

  await triage.getByRole("button", { name: "Expand stage triage" }).click();
  await triage.getByRole("button", { name: "Show details" }).click();
  await expect(triage.locator("[data-stage-details]")).toContainText("The manager caches every namespace's objects today.");
});

// AC-M28-8: the plan stage reads as tabs — Decisions | Spec | Units | Validation plan — with the Units as a table
// (dependencies, criteria, obligations; a criterion delivered by two Units) and the validation plan's checks.
test("AC-M28-8: the plan stage's tabs", async ({ page }) => {
  await page.goto("/items/plan-decide-item-2");
  const plan = page.locator('[data-card="stage-plan"]');
  // With the plan's decisions open, the plan stage card is expanded on its details (ADR-0139 §4).
  const tabs = plan.locator("[data-plan-tabs]");
  await expect(tabs.getByRole("tab", { name: "Decisions" })).toHaveAttribute("aria-selected", "true");
  // The Decisions tab shows the plan's decision sheet (answerable while its Clarification is open).
  await expect(tabs.locator("[data-decisions-tab] [data-decisions-view]")).toBeVisible();
  await tabs.getByRole("tab", { name: "Spec" }).click();
  await expect(tabs.getByText("Only own objects are cached and watched.")).toBeVisible();
  await tabs.getByRole("tab", { name: "Units" }).click();
  const units = tabs.locator("[data-units-table]");
  await expect(units.getByRole("row", { name: /U4 Watch only own objects U3 AC7, AC8/ })).toBeVisible();
  await expect(units.getByRole("row", { name: /U3 Cache only own objects/ })).toContainText("AC7");
  await tabs.getByRole("tab", { name: "Validation plan" }).click();
  await expect(tabs.locator("[data-validation-table]")).toContainText("repo/unit");
  await expect(tabs).toContainText("Preflight: repo/build");
});

// AC-M28-14: the Validation plan tab reads the live planner's shape (criterion/manual/prerequisites) as well as the
// skill's (id/description/preflight): every criterion is labelled and a manual review is resolved to its text.
test("AC-M28-14: the validation plan tab reads both plan shapes", async ({ page }) => {
  await page.goto("/items/plan-decide-item-3");
  const tabs = page.locator("[data-plan-tabs]");
  await tabs.getByRole("tab", { name: "Validation plan" }).click();
  const table = tabs.locator("[data-validation-table]");
  await expect(table).toContainText("AC1");
  await expect(table).toContainText("AC2");
  await expect(table).toContainText("Confirm manager.yaml memory 512Mi/1Gi.");
  await expect(tabs).toContainText("Prerequisites: repo/preflight");
});
