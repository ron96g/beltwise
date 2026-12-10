// Browser acceptance test for inline feedback (M20, ADR-0123). It proves AC-M20-7: the console renders an artifact, lets
// the human select a passage and submit a note, shows the submitted notes on the artifact, and writes the note through
// the console's one write route (a POST forwarded to the UI listener).

import { expect, test } from "./fixtures";
import type { Page } from "@playwright/test";

// selectPassage selects a passage inside the annotatable artifact and fires the mouseup the component listens for.
async function selectPassage(page: Page) {
  await page.evaluate(() => {
    const root = document.querySelector("[data-artifact-feedback]");
    if (!root) throw new Error("no annotatable artifact on the page");
    const walker = document.createTreeWalker(root, NodeFilter.SHOW_TEXT);
    let node = walker.nextNode() as Text | null;
    while (node && node.data.trim().length < 4) node = walker.nextNode() as Text | null;
    if (!node) throw new Error("no text to select");
    const range = document.createRange();
    range.setStart(node, 0);
    range.setEnd(node, Math.min(node.data.length, 30));
    const sel = window.getSelection();
    sel?.removeAllRanges();
    sel?.addRange(range);
  });
  await page.locator("[data-annotatable]").dispatchEvent("mouseup");
}

// AC-M20-7: the human selects a passage, submits a note, and the note is written and shown on the artifact.
test("AC-M20-7: a human selects a passage, submits a note, and it is written and shown", async ({ page }) => {
  await page.goto("/items/plan-item");

  // The phase's main artifact is annotatable, and it already carries a submitted note from the API.
  await expect(page.locator("[data-artifact-feedback]")).toBeVisible();
  await expect(page.locator("[data-feedback-note]").filter({ hasText: "Prefer the minimal option" })).toBeVisible();

  // Selecting a passage opens the note form with the selected passage quoted.
  await selectPassage(page);
  const form = page.locator("[data-feedback-form]");
  await expect(form).toBeVisible();
  await expect(page.locator("[data-feedback-quote]")).toBeVisible();

  // Submitting the note writes it through the console's write route and shows it on the artifact.
  await page.getByLabel("Your note").fill("Please add a rollback step.");
  await page.getByRole("button", { name: "Add note" }).click();
  await expect(page.locator("[data-feedback-note]").filter({ hasText: "Please add a rollback step." })).toBeVisible();

  // The note was written to the API: after a reload it is served back and shown on the artifact.
  await page.reload();
  await expect(page.locator("[data-feedback-note]").filter({ hasText: "Please add a rollback step." })).toBeVisible();
});
