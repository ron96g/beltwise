// Browser acceptance tests for the M28 follow-ups — a short Inception, a readable decision sheet and one place for the
// plan (ADR-0139 §3/§4).

import { expect, test } from "./fixtures";

const STUB = "http://127.0.0.1:3199";

// AC-M28-10: every block below the stage cards folds: the phase's main artifact shows a summary and is folded (the
// phase has stage cards), Metrics is folded; there is no Planning panel; folded, the page is short.
test("AC-M28-10: the Inception page is short when folded", async ({ page }) => {
  await page.goto("/items/spectre-item");
  const phasePanel = page.locator('[data-card="phase-inception"]');
  await expect(phasePanel).toHaveAttribute("data-open", "false");
  await expect(phasePanel.locator("[data-phase-summary]")).toContainText("AI plan review");
  await expect(page.getByText("Finding 60: the plan covers point 60.")).toHaveCount(0);
  await expect(page.locator('[data-card="panel-metrics"]')).toHaveAttribute("data-open", "false");
  await expect(page.locator('[data-card="panel-metrics"]')).toContainText("6 runs · 6 succeeded");
  await expect(page.locator('[data-panel="planning"], [data-card="panel-planning"]')).toHaveCount(0);
  const folded = await page.evaluate(() => document.documentElement.scrollHeight);

  await phasePanel.getByRole("button", { name: "Expand phase inception" }).click();
  await expect(page.getByText("Finding 60: the plan covers point 60.")).toBeVisible();
  // A long artifact is a preview until "Read full" (ADR-0209 §1).
  await phasePanel.locator("[data-read-full]").first().click();
  const expanded = await page.evaluate(() => document.documentElement.scrollHeight);
  expect(folded).toBeLessThan(2000);
  expect(expanded).toBeGreaterThan(folded + 800);

  // The fold state persists.
  await page.reload();
  await expect(page.locator('[data-card="phase-inception"]')).toHaveAttribute("data-open", "true");
});

// AC-M28-11: the plan stage card's Decisions tab shows the DecisionsView (a progress header; per decision an id badge,
// the question, Required/Optional and open badges, radio-style options with "Recommended" marked, the rationale behind
// "Why") and the risks as a list; a plan from before decision Clarifications offers "Restart from plan" there.
test("AC-M28-11: decisions are readable and a pre-M28 plan offers a restart to answer them", async ({ page, request }) => {
  await page.goto("/items/spectre-item");
  const plan = page.locator('[data-card="stage-plan"]');
  await plan.getByRole("button", { name: "Expand stage plan" }).click();
  await plan.getByRole("button", { name: "Show details" }).click();
  const tab = plan.locator("[data-decisions-tab]");
  const view = tab.locator("[data-decisions-view]");
  await expect(view.locator("[data-decisions-progress]")).toHaveText("0 of 4 decided · 2 required open");
  const d1 = view.locator('[data-decision="D1"]');
  await expect(d1.getByText("Which namespaces does the cache cover?")).toBeVisible();
  await expect(d1.locator("[data-required]")).toHaveText("Required");
  await expect(d1.locator("[data-decision-status]")).toHaveText("open");
  await expect(d1.locator('[data-option="per-namespace"]').getByText("Recommended")).toBeVisible();
  await expect(d1.getByRole("radio", { name: "per-namespace" })).toBeDisabled();
  await expect(view.locator('[data-decision="D3"]').getByText("Optional")).toBeVisible();
  await expect(view.getByText("Required: true")).toHaveCount(0);
  await expect(d1.locator("[data-rationale]")).toHaveCount(0);
  await d1.getByRole("button", { name: "Why" }).click();
  await expect(d1.locator("[data-rationale] strong", { hasText: "Least privilege" })).toBeVisible();
  const risks = tab.locator("[data-plan-risks] li");
  await expect(risks).toHaveCount(3);
  await expect(risks.first()).toContainText("Missing RBAC for the leader-election namespace");

  const hint = view.locator("[data-restart-hint]");
  await expect(hint).toContainText("Restart from plan to answer these decisions");
  await hint.getByRole("button", { name: "Restart from stage plan" }).click();
  await page.getByRole("dialog", { name: "Restart from stage “plan”?" }).getByRole("button", { name: "Confirm restart" }).click();
  await expect(page.getByText("spectre-item: restarting from plan")).toBeVisible();
  const posted = await (await request.get(`${STUB}/__test/decisions`)).json();
  expect(posted).toContainEqual({ restart: "spectre-item", stage: "plan" });
});

// AC-M28-12: with an open decisions Clarification the decisions are answered in Action required (interactive), and the
// plan stage card opens on its Decisions tab showing the same view read-only with "Answer in Action required ↑"; there
// is no Planning panel.
test("AC-M28-12: open decisions are answered in Action required; the plan card points there", async ({ page }) => {
  await page.goto("/items/plan-decide-item-2");
  const action = page.locator("[data-action-required] [data-decisions-view]");
  await expect(action.getByRole("button", { name: "Submit decisions" })).toBeVisible();
  await expect(action.locator('[data-decision="D1"]').getByRole("radio", { name: "per-namespace" })).toBeEnabled();
  await expect(page.locator('[data-panel="planning"]')).toHaveCount(0);

  const plan = page.locator('[data-card="stage-plan"]');
  await expect(plan).toHaveAttribute("data-open", "true");
  const tabs = plan.locator("[data-plan-tabs]");
  await expect(tabs.getByRole("tab", { name: "Decisions" })).toHaveAttribute("aria-selected", "true");
  const readonly = tabs.locator("[data-decisions-view]");
  await expect(readonly.getByRole("button", { name: "Submit decisions" })).toHaveCount(0);
  await expect(readonly.locator('[data-decision="D1"]').getByRole("radio", { name: "per-namespace" })).toBeDisabled();
  await expect(readonly.locator("[data-restart-hint]")).toHaveCount(0);
  await readonly.getByRole("button", { name: "Answer in Action required ↑" }).click();
  await expect(page.locator("[data-action-required]")).toBeInViewport();
});
