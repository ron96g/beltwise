// Browser acceptance tests for RT1 — a readable retrospective report (ADR-0196). The stub serves a live analyst's report.

import type { Page } from "@playwright/test";

import { expect, test } from "./fixtures";

async function openReport(page: Page, item: string) {
  await page.goto(`/items/${item}`);
  await page.getByRole("tab", { name: /^improvement/ }).click();
  const card = page.locator("[data-card=stage-analyze]");
  if ((await card.getAttribute("data-open")) !== "true") {
    await card.getByRole("button", { name: /Expand stage analyze/ }).click();
  }
  await card.getByRole("button", { name: /Show details/ }).click();
  // A long report is a preview until "Read full" (ADR-0209 §1).
  await card.getByRole("button", { name: /^Read full/ }).first().click();
  return card.locator("[data-retrospective-report]");
}

// AC-RT1-8: the header shows the window, the counts and the summary as Markdown; no raw JSON.
test("AC-RT1-8: the retrospective report header", async ({ page }) => {
  const report = await openReport(page, "retro-read-item");
  await expect(report.locator("[data-retro-window]")).toHaveText("1 day to 2026-12-05");
  await expect(report.locator("[data-retro-counts]")).toContainText("2 action items · 3 issues");
  await expect(report.locator("[data-retro-header] p").first()).toBeVisible();
  await expect(page.getByText('"decisions"')).toHaveCount(0);
});

// AC-RT1-9: an action item is a card: target chip, recommendation, problem, proposal as Markdown with its code block,
// and its expected effect in plain language from the metric's registered display: the sentence, the caption, a scale
// with labelled "now" and "goal" markers, the gap and a legend, accessible as one sentence; few samples are an amber
// "few data (n=…)" badge with an explaining tooltip.
test("AC-RT1-9: action items read as cards with their expected effect", async ({ page }) => {
  const report = await openReport(page, "retro-read-item");
  const ai1 = report.locator('[data-action-item="ai-1"]');
  await expect(ai1.locator("[data-target]")).toHaveText("Skill · specialist-review");
  await expect(ai1.locator("[data-recommendation]")).toHaveText("recommends accept");
  await expect(ai1.locator("[data-problem]")).toContainText("branch-findings");
  await expect(ai1.locator("[data-proposal] pre code")).toContainText('"branch":"security"');
  const effect = ai1.locator("[data-effect]");
  await expect(effect.locator("[data-effect-sentence]")).toHaveText("Refused publishes (branch-findings) · now 38.5 % → goal ≤ 10 % · lower is better");
  await expect(effect.locator("[data-effect-caption]")).toHaveText(
    "measured over 26 publishes; re-checked at the next retrospective once ≥ 12 new publishes used the changed definition");
  await expect(effect.locator("[data-marker=now]")).toContainText("now 38.5 %");
  await expect(effect.locator("[data-marker=goal]")).toContainText("goal 10 %");
  await expect(effect.locator("[data-effect-gap-label]")).toHaveText("−74 % to goal");
  await expect(effect.locator("[data-effect-legend]")).toContainText("now");
  await expect(effect.getByRole("img")).toHaveAttribute("aria-label", /Refused publishes \(branch-findings\) · now 38\.5 % → goal ≤ 10 %/);
  await expect(effect.locator("[data-few-data]")).toHaveCount(0);
  const few = report.locator('[data-action-item="ai-2"] [data-few-data]');
  await expect(few).toHaveText("few data (n=4)");
  await few.hover();
  await expect(page.getByRole("tooltip")).toContainText("the baseline is uncertain");
  await expect(report.locator('[data-decided="ai-1"] [data-decided-answer]')).toHaveText("accept");
});

// AC-RT1-10: evidence is collapsed behind a count; open, it is grouped by item with short labels, the full name in a
// tooltip, each run chip linking to its run inspector.
test("AC-RT1-10: evidence chips are short, grouped and link to the run", async ({ page }) => {
  const report = await openReport(page, "retro-read-item");
  const ai1 = report.locator('[data-action-item="ai-1"]');
  const toggle = ai1.locator("[data-evidence-toggle]");
  await expect(toggle).toHaveText("8 runs");
  await expect(ai1.locator("[data-evidence-chip]")).toHaveCount(0);
  await toggle.click();
  await expect(ai1.locator('[data-evidence-group="controlplane-pull-requests-887"]')).toBeVisible();
  const chip = ai1.locator('[data-evidence-chip="controlplane-pull-requests-887-analyze-specialist-review-design-r4"]');
  await expect(chip).toHaveText("887 · design · r4");
  await expect(chip).toHaveAttribute("href", "/items/controlplane-pull-requests-887?run=controlplane-pull-requests-887-analyze-specialist-review-design-r4");
  await chip.hover();
  await expect(page.getByRole("tooltip")).toHaveText("controlplane-pull-requests-887-analyze-specialist-review-design-r4");
});

// AC-RT1-11: issues as compact cards with evidence chips, went-well as a success list, earlier action items as a table
// with a verdict badge each, in both colour schemes.
test("AC-RT1-11: issues, went well and earlier action items", async ({ page }) => {
  const report = await openReport(page, "retro-read-item");
  await expect(report.locator("[data-retro-issue]")).toHaveCount(3);
  await expect(report.locator("[data-retro-issue]").first().locator("[data-evidence-toggle]")).toBeVisible();
  await expect(report.locator("[data-retro-went-well] li").first()).toBeVisible();
  for (const v of ["improved", "regressed", "no-change", "insufficient-data", "not-applied"]) {
    await expect(report.locator(`[data-verdict="${v}"]`)).toHaveText(v.replaceAll("-", " "));
  }
  // An earlier item shows an "after change" marker and the verdict in a sentence.
  const improved = report.locator('[data-previous="ai-1"]');
  await expect(improved.locator("[data-verdict-sentence]")).toHaveText("improved: 38.5 % → 12 % · n=14");
  await expect(improved.locator("[data-marker=after]")).toContainText("after change 12 %");
  const bg = (v: string) => report.locator(`[data-verdict="${v}"]`).evaluate((el) => getComputedStyle(el).backgroundColor);
  expect(await bg("improved")).not.toEqual(await bg("regressed"));
  await page.getByRole("button", { name: "Switch to light" }).click();
  await expect(page.locator("html")).toHaveAttribute("data-mantine-color-scheme", "light");
  expect(await bg("improved")).not.toEqual(await bg("regressed"));
});

// AC-RT1-12: Action required answers the action items on the same cards (accept/reject/other + note), with a generic
// title and message.
test("AC-RT1-12: Action required answers the action items on the same cards", async ({ page }) => {
  await page.goto("/items/retro-item");
  await expect(page.getByText("waiting for your decisions").first()).toBeVisible();
  const sheet = page.locator("[data-action-required] [data-decision-sheet]");
  const ai1 = sheet.locator('[data-decision="ai-1"]');
  await expect(ai1.locator("[data-target]")).toHaveText("Skill · specialist-review");
  await expect(ai1.locator("[data-effect-sentence]")).toContainText("now 38.5 % → goal ≤ 10 %");
  await ai1.getByRole("radio", { name: "accept" }).check();
  const ai2 = sheet.locator('[data-decision="ai-2"]');
  await ai2.getByRole("radio", { name: "Other" }).check();
  await ai2.getByLabel("Your choice").fill("accept, but only for the design branch");
  await sheet.getByRole("button", { name: "Submit decisions" }).click();
  const posted = page.waitForRequest((r) => r.method() === "POST" && r.url().endsWith("/clarifications/retro-item-analyze-decisions-r1/answers"));
  await page.getByRole("dialog").getByRole("button", { name: /Confirm/ }).click();
  expect((await posted).postDataJSON()).toEqual({
    answers: [
      { decisionId: "ai-1", choice: "accept" },
      { decisionId: "ai-2", choice: "other", note: "accept, but only for the design branch" },
    ],
  });
});

// AC-RT1-13: the analyze stage card summarises the report at a glance.
test("AC-RT1-13: the stage card summarises the retrospective report", async ({ page }) => {
  await page.goto("/items/retro-read-item");
  await page.getByRole("tab", { name: /^improvement/ }).click();
  await expect(page.locator("[data-stage-summary=retrospective-report] [data-retro-summary]")).toContainText("2 action items");
  await expect(page.locator("[data-stage-summary=retrospective-report] [data-retro-summary]")).toContainText("1 accept");
});
