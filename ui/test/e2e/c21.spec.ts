// Browser acceptance tests for C21 — the verification report has a schema and reads as a document (ADR-0159).

import type { Page } from "@playwright/test";

import { expect, test } from "./fixtures";

async function openVerifyDetails(page: Page, item: string) {
  await page.goto(`/items/${item}`);
  await page.getByRole("tab", { name: /verification/i }).click();
  const card = page.locator("[data-card=stage-code-review]");
  if ((await card.getAttribute("data-open")) !== "true") {
    await card.getByRole("button", { name: /Expand stage code-review/ }).click();
  }
  return card;
}

// AC-C21-3: a verification-report renders as a document: the outcome badge and commit, a criteria table with a
// coloured status badge per row (distinct in dark and light) and the evidence's repo:path:line as code, the gaps as a warning alert; no raw JSON
// until the Raw JSON toggle opens it.
test("AC-C21-3: a verification-report renders readably, with a Raw JSON toggle", async ({ page }) => {
  const card = await openVerifyDetails(page, "verify-item");
  await card.getByRole("button", { name: /Show details/ }).click();
  const report = card.locator("[data-verification-report]");
  await expect(report.locator("[data-outcome]")).toHaveText("partial");
  await expect(report.locator("[data-commit]")).toHaveText("3f9c2ab7d1e0");
  await expect(report.locator("[data-criterion]")).toHaveCount(7);
  await expect(report.locator("[data-criterion=AC1] [data-status=verified]")).toHaveText("verified");
  await expect(report.locator("[data-criterion=AC3] [data-status=awaiting-evidence]")).toHaveText("awaiting evidence");
  await expect(report.locator("[data-criterion=AC6] [data-status=manual-review-pending]")).toHaveText("manual");
  // Distinct colours: the verified badge is not the awaiting-evidence one.
  const bg = (sel: string) => report.locator(sel).evaluate((el) => getComputedStyle(el).backgroundColor);
  expect(await bg("[data-criterion=AC1] [data-status]")).not.toEqual(await bg("[data-criterion=AC3] [data-status]"));
  await expect(report.locator("[data-criterion=AC7] code")).toHaveText("controlplane:cmd/main.go:88");
  await expect(report.locator("[data-report-gaps]")).toContainText("AC3 to AC5 await evidence");
  await expect(card.getByText('"criteria"')).toHaveCount(0);

  const structured = card.locator('[data-structured-artifact="verification-report"]');
  // A long report is a preview until "Read full" (ADR-0209 §1).
  await card.getByRole("button", { name: /^Read full verification-report/ }).click();
  await structured.getByRole("button", { name: "Raw JSON" }).click();
  await expect(structured.locator("[data-raw-json]")).toContainText('"outcome": "partial"');

  // The light scheme reads too: the badges keep distinct colours.
  await page.getByRole("button", { name: "Switch to light" }).click();
  await expect(page.locator("html")).toHaveAttribute("data-mantine-color-scheme", "light");
  await expect(report.locator("[data-outcome]")).toBeVisible();
  expect(await bg("[data-criterion=AC1] [data-status]")).not.toEqual(await bg("[data-criterion=AC3] [data-status]"));
});

// AC-C21-4: the verify stage card summarises the report at a glance by status counts.
test("AC-C21-4: the stage card summarises the verification report", async ({ page }) => {
  await page.goto("/items/verify-item");
  await page.getByRole("tab", { name: /verification/i }).click();
  await expect(page.locator("[data-stage-summary=verification-report] [data-verification-summary]")).toContainText(
    "2/7 verified · 1 by inspection · 3 awaiting evidence · 1 manual",
  );
});

// AC-C21-5: a legacy (pre-ADR-0159) YAML report keeps rendering raw, with the generic summary and no console error.
test("AC-C21-5: a legacy YAML verification report still renders raw", async ({ page }) => {
  const card = await openVerifyDetails(page, "legacy-verify-item");
  await expect(page.locator("[data-stage-summary=verification-report]")).toBeVisible();
  await expect(page.locator("[data-verification-summary]")).toHaveCount(0);
  await card.getByRole("button", { name: /Show details/ }).click();
  await expect(card.locator("[data-stage-details]")).toContainText("evidence_status: build passed, tests not run");
  await expect(card.locator("[data-verification-report]")).toHaveCount(0);
});

// AC-C21-6: inline feedback works on the rendered report: selecting a passage opens the feedback popover.
test("AC-C21-6: inline feedback works on a rendered verification report", async ({ page }) => {
  const card = await openVerifyDetails(page, "verify-item");
  await card.getByRole("button", { name: /Show details/ }).click();
  await expect(card.locator("[data-verification-report]")).toBeVisible();
  await page.evaluate(() => {
    const el = document.querySelector("[data-card=stage-code-review] [data-report-gaps] li")!;
    const walker = document.createTreeWalker(el, NodeFilter.SHOW_TEXT);
    let node = walker.nextNode() as Text | null;
    while (node && node.data.trim().length < 8) node = walker.nextNode() as Text | null;
    const range = document.createRange();
    range.setStart(node!, 0);
    range.setEnd(node!, Math.min(node!.data.length, 16));
    window.getSelection()?.removeAllRanges();
    window.getSelection()?.addRange(range);
    el.closest("[data-annotatable]")?.dispatchEvent(new MouseEvent("mouseup", { bubbles: true }));
  });
  const popover = page.locator("[data-selection-popover]");
  await expect(popover).toBeVisible();
  await expect(popover.locator("[data-feedback-quote]")).toContainText("AC3 to AC5");
});
