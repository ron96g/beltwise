// Browser acceptance tests for C23 — the result stays visible; a blocked item says why (ADR-0165).

import { expect, test } from "./fixtures";

async function expectResult(page: import("@playwright/test").Page, name: string) {
  await page.goto(`/items/${name}`);
  const result = page.locator("[data-result]");
  await expect(result).toBeVisible();
  await expect(result).toHaveAttribute("data-result-gate", "review-verdict");
  // Unfolded: the report's verdict and findings and the explanation's diagram are shown without a click.
  const report = result.locator('[data-result-artifact="pr-review-report"] [data-pr-review-report]');
  await expect(report.locator("[data-verdict]")).toHaveText("partially-accepted");
  await expect(report.locator('[data-finding-file="controlplane-api/internal/files/controller.go"] [data-finding]')).toHaveCount(2);
  const explanation = result.locator('[data-result-artifact="pr-explanation"]');
  await expect(explanation).toContainText("The listener edge is new.");
  await expect(explanation.locator(".sf-markdown svg").first()).toBeVisible({ timeout: 15_000 });
  // The decision document leads.
  await expect(result.locator("[data-result-artifact]").first()).toHaveAttribute("data-result-artifact", "pr-review-report");
  return result;
}

// AC-C23-6: a Done pr-review item shows the Result unfolded (the approved report and the explanation with its diagram)
// and how the review was posted.
test("AC-C23-6: a Done item shows its result and how it was posted", async ({ page }) => {
  const result = await expectResult(page, "result-done");
  await expect(result.locator("[data-publications]")).toContainText("posted as a comment (own pull request)");
});

// AC-C23-7: an item Blocked after its gate, and one publishing past it, still show the Result; an item waiting at the
// gate shows none (its artifacts are in Action required).
test("AC-C23-7: the result stays visible when blocked or publishing after the gate", async ({ page }) => {
  const blocked = await expectResult(page, "result-blocked");
  await expect(blocked.locator("[data-publications]")).toContainText("publish-pr-review failed");
  await expectResult(page, "result-publishing");
  await page.goto("/items/verdict-approve");
  await expect(page.locator("[data-action-required]")).toBeVisible();
  await expect(page.locator("[data-result]")).toHaveCount(0);
});

// AC-C23-8: a publication that failed for good shows a readable reason (the forge's text, no raw JSON), the remedy
// (restart from the stage) and the raw details behind a toggle; nothing mentions a clarification or answers.
test("AC-C23-8: a blocked publication reads clearly, with the raw details behind a toggle", async ({ page }) => {
  await page.goto("/items/result-blocked");
  const panel = page.locator("[data-action-required]");
  await expect(panel.locator("[data-blocked]")).toHaveText(
    "Publication failed: GitHub refused the pull request review #883 on acme/app (HTTP 422): Review Can not request changes on your own pull request",
  );
  await expect(panel.locator("[data-blocked-remedy]")).toHaveText("Fix the cause, then restart from “publish-review”.");
  await expect(panel.locator("[data-blocked-raw]")).toBeHidden();
  await expect(panel.getByText('"errors"')).toHaveCount(0);
  await panel.locator("[data-blocked-raw-toggle]").click();
  await expect(panel.locator("[data-blocked-raw]")).toContainText('"errors":["Review Can not request changes on your own pull request"]');
  await expect(page.locator("[data-now-strip]")).toContainText("restart from “publish-review”");
  // The reason is said once, in Action required; no "Now in" card repeats it (ADR-0190 §5).
  await expect(page.locator("[data-now-in]")).toHaveCount(0);
  for (const where of ["[data-now-strip]", "[data-action-required]"]) {
    await expect(page.locator(where).getByText(/clarification|answers/i)).toHaveCount(0);
  }
});

// AC-C23-8 (restart): an item restarted and then Blocked for another reason names that reason, never the superseded
// publication failure.
test("AC-C23-8: a superseded publication failure is not the blocked reason", async ({ page }) => {
  await page.goto("/items/result-restarted");
  const panel = page.locator("[data-action-required]");
  await expect(panel.locator("[data-blocked]")).toHaveText("the loop on outcome rejected used all 2 attempt(s)");
  await expect(panel.locator("[data-blocked-cause]")).toHaveAttribute("data-blocked-cause", "other");
  // Blocked: the reason is in Action required only, no "Now in" card (ADR-0190 §5).
  await expect(page.locator("[data-now-in]")).toHaveCount(0);
});

// AC-C23-9: inline feedback works on the Result: selecting a passage opens the feedback popover.
test("AC-C23-9: inline feedback works on the result", async ({ page }) => {
  await page.goto("/items/result-done");
  await expect(page.locator("[data-result]")).toBeVisible();
  await page.evaluate(() => {
    const el = document.querySelector('[data-result] [data-result-artifact="pr-explanation"]')!;
    const walker = document.createTreeWalker(el, NodeFilter.SHOW_TEXT);
    let node = walker.nextNode() as Text | null;
    while (node && !node.data.includes("listener edge")) node = walker.nextNode() as Text | null;
    const start = node!.data.indexOf("listener edge");
    const range = document.createRange();
    range.setStart(node!, start);
    range.setEnd(node!, start + "listener edge".length);
    window.getSelection()?.removeAllRanges();
    window.getSelection()?.addRange(range);
    node!.parentElement!.closest("[data-annotatable]")?.dispatchEvent(new MouseEvent("mouseup", { bubbles: true }));
  });
  const popover = page.locator("[data-selection-popover]");
  await expect(popover).toBeVisible();
  await expect(popover.locator("[data-feedback-quote]")).toContainText("listener edge");
});
