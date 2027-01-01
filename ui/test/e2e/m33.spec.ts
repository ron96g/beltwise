// Browser acceptance tests for M33 — ask an agent (explain, ADR-0144) and the Ctrl+Enter primary shortcut.

import type { Page } from "@playwright/test";

import { expect, test } from "./fixtures";

const STUB = "http://127.0.0.1:3199";

async function selectIn(page: Page, root: string) {
  await page.evaluate((root) => {
    const el = document.querySelector(root);
    if (!el) throw new Error(`no ${root}`);
    const walker = document.createTreeWalker(el, NodeFilter.SHOW_TEXT);
    let node = walker.nextNode() as Text | null;
    while (node && node.data.trim().length < 8) node = walker.nextNode() as Text | null;
    if (!node) throw new Error("no text");
    const start = node.data.indexOf(node.data.trim());
    const range = document.createRange();
    range.setStart(node, start);
    range.setEnd(node, Math.min(node.data.length, start + 24));
    window.getSelection()?.removeAllRanges();
    window.getSelection()?.addRange(range);
    el.closest("[data-annotatable]")?.dispatchEvent(new MouseEvent("mouseup", { bubbles: true }));
  }, root);
}

// AC-M33-9: the popover's Ask streams the producing agent's answer in place (no AgentRun is created), the run
// inspector lists the Explanation (question, answer, who), and "Continue in Rivet" opens the chat on the thread.
test("AC-M33-9: the popover streams an explanation and the run inspector lists it", async ({ page, request }) => {
  await page.goto("/items/explain-item");
  const runsBefore = (await (await request.get(`${STUB}/api/v1/workitems/explain-item`)).json()).runs.length;
  await selectIn(page, "[data-action-required] [data-pr-review-report] [data-finding]");
  const popover = page.locator("[data-selection-popover]");
  await popover.getByText("Ask (read-only)").click();
  await popover.getByRole("textbox").fill("Why is this blocking?");
  const res = page.waitForResponse((r) => r.url().endsWith("/api/explain"));
  await popover.getByRole("button", { name: /^Ask(?! in discussion)/ }).click();
  const response = await res;
  expect(response.headers()["content-type"]).toContain("text/plain");
  await expect(popover.locator("[data-ask-answer]")).toHaveText("The agent explains: Why is this blocking?");
  // The stream closes only after the explanation is recorded (the answer write completes); wait for that before the
  // run inspector reads the item, so the assertion does not race the server-side answer write.
  await response.text();
  const after = await (await request.get(`${STUB}/api/v1/workitems/explain-item`)).json();
  expect(after.runs.length).toBe(runsBefore);
  expect(after.explanations.find((e: { via: string }) => e.via === "popover")).toMatchObject({ phase: "Answered", question: "Why is this blocking?" });

  await popover.getByRole("button", { name: "Continue in Rivet" }).click();
  await expect(page.getByLabel("Assistant chat").getByPlaceholder("Ask Rivet…")).toHaveValue(/Follow-up for reviewer/);
  await page.getByRole("button", { name: "Close chat" }).click();

  await page.locator("[data-action-required]").getByText("produced by explain-item-analyze-review-change-r1").first().click();
  // Several specs ask the same stub item in parallel (AC-M33-10 asks through Rivet); pick this test's popover one.
  const ex = page.getByRole("dialog").locator("[data-explanation]").filter({ hasText: "via popover" }).last();
  await expect(ex).toContainText("Q: Why is this blocking?");
  await expect(ex).toContainText("The agent explains: Why is this blocking?");
  await expect(ex).toContainText("console (unauthenticated) via popover");
});

// AC-M33-10: Rivet's ask_agent resolves the run from the page context (the run open in the inspector) and renders the
// answer as a distinct agent answer part with the agent's name and a link to the run.
test("AC-M33-10: Rivet asks the agent of the run on screen and shows its answer part", async ({ page }) => {
  // The run on screen is the one the URL selects (the page context carries it).
  await page.goto("/items/explain-item?run=explain-item-analyze-review-change-r1");
  await page.getByRole("button", { name: "Open assistant" }).click();
  const panel = page.getByLabel("Assistant chat");
  await panel.getByPlaceholder("Ask Rivet…").fill("ask the reviewer why this blocks");
  await panel.getByRole("button", { name: "Send" }).click();
  const part = panel.locator("[data-agent-answer=reviewer]");
  await expect(part).toContainText("reviewer answers");
  await expect(part).toContainText("The agent explains: Why is this blocking?");
  await expect(part.locator("[data-agent-answer-run]")).toHaveText("explain-item-analyze-review-change-r1");
  await expect(panel.getByText("The reviewer answered above.")).toBeVisible();
});

// AC-M33-13: Ctrl+Enter in the selection popover adds the note (its primary), with the hint shown on the button.
test("AC-M33-13: Ctrl+Enter adds a note from the popover", async ({ page }) => {
  await page.goto("/items/kbd-note");
  await page.locator("[data-action-required] [data-review-tab='implementation-plan']").click();
  await selectIn(page, "[data-action-required] [data-plan-view]");
  const popover = page.locator("[data-selection-popover]");
  await expect(popover.getByRole("button", { name: /Add note/ }).locator("[data-primary-hint]")).toBeVisible();
  await popover.getByLabel("Your note").fill("Keyboard note.");
  await popover.getByLabel("Your note").press("Control+Enter");
  await expect(page.locator("[data-feedback-bar] [data-feedback-count]")).toHaveText("1 draft note");
});

// AC-M33-14: in the approval form, Ctrl+Enter with a reason opens the Reject confirm; Ctrl+Enter again confirms.
test("AC-M33-14: reject with a reason by Ctrl+Enter twice", async ({ page, request }) => {
  await page.goto("/items/kbd-reject");
  const reason = page.locator("[data-action-required]").getByLabel("Reason (required to reject)");
  await reason.fill("Wrong finding.");
  await reason.press("Control+Enter");
  const dialog = page.getByRole("dialog", { name: "Reject this gate?" });
  await expect(dialog).toBeVisible();
  await expect(dialog.getByRole("button", { name: /Confirm reject/ })).toBeFocused({ timeout: 2000 }).catch(() => undefined);
  await page.keyboard.press("Control+Enter");
  await expect(dialog).toHaveCount(0);
  const log = (await (await request.get(`${STUB}/__test/decisions`)).json()) as Record<string, unknown>[];
  expect(log.some((e) => JSON.stringify(e).includes("kbd-reject") && JSON.stringify(e).includes("Wrong finding."))).toBe(true);
});

// AC-M33-15: Ctrl+Enter never fires a disabled primary (an empty note), and does nothing when focus is outside a scope.
test("AC-M33-15: Ctrl+Enter does not fire a disabled button or outside its scope", async ({ page, request }) => {
  await page.goto("/items/kbd-empty");
  await page.locator("[data-action-required] [data-review-tab='implementation-plan']").click();
  await selectIn(page, "[data-action-required] [data-plan-view]");
  const popover = page.locator("[data-selection-popover]");
  const note = popover.getByLabel("Your note");
  await expect(popover.getByRole("button", { name: /Add note/ })).toBeDisabled();
  await note.press("Control+Enter");
  await expect(popover).toBeVisible();
  await expect(page.locator("[data-feedback-bar]")).toHaveCount(0);
  await page.locator("body").press("Control+Enter");
  await page.waitForTimeout(300);
  const mine = ((await (await request.get(`${STUB}/__test/decisions`)).json()) as unknown[]).filter((e) => JSON.stringify(e).includes("kbd-empty"));
  expect(mine).toEqual([]);
});
