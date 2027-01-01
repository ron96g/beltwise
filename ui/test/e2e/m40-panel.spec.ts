// Browser acceptance tests for M40's discussion panel features (ADR-0191 §8–§10): cite a passage, a new conversation,
// maximize/restore, Enter to send.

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

async function openPanel(page: Page, item: string) {
  await page.goto(`/items/${item}`);
  await page.locator("[data-discuss-button]").click();
  const panel = page.locator("[data-discussion-panel]");
  await expect(panel.locator("[data-discussion-phase]")).toHaveText("Ready");
  return panel;
}

// AC-M40-12: selecting a passage in an artifact (and in the panel's own answer) offers "Ask in discussion" in the same
// popover; it opens the panel with removable quote chips; the turn sends the quotes, and the bubble shows them quoted.
test("AC-M40-12: a cited passage reaches the discussion as a quote", async ({ page, request }) => {
  await page.goto("/items/kbd-empty");
  await selectIn(page, "[data-action-required] [data-pr-review-report] [data-finding]");
  const popover = page.locator("[data-selection-popover]");
  await expect(popover.getByText("Feedback", { exact: true })).toBeVisible();
  await popover.locator("[data-cite-discussion]").click();
  const panel = page.locator("[data-discussion-panel]");
  await expect(panel).toBeVisible();
  await expect(panel.locator("[data-quote-chip]")).toHaveCount(1);
  await expect(panel.locator("[data-quote-chip]")).toContainText("(pr-review-report)");

  // The panel's own answers can be cited too (cite-only: no Feedback/Ask there).
  await panel.locator("[data-discussion-input]").fill("hello");
  await panel.locator("[data-discussion-send]").click();
  await expect(panel.locator("[data-thread-assistant]").last()).toContainText("returns early");
  await selectIn(page, "[data-discussion-panel] [data-thread-assistant] [data-annotatable]");
  await expect(popover.locator("[data-cite-discussion]")).toBeVisible();
  await expect(popover.getByText("Feedback", { exact: true })).toHaveCount(0);
  await popover.locator("[data-cite-discussion]").click();
  await expect(panel.locator("[data-quote-chip]")).toHaveCount(1);
  await expect(panel.locator("[data-quote-chip]").first()).toContainText("discussion answer");
  // Several quotes: cite the artifact again, then remove it.
  await selectIn(page, "[data-action-required] [data-pr-review-report] [data-finding]");
  await popover.locator("[data-cite-discussion]").click();
  await expect(panel.locator("[data-quote-chip]")).toHaveCount(2);
  await panel.locator("[data-quote-chip]").nth(1).getByLabel("Remove quote").click();
  await expect(panel.locator("[data-quote-chip]")).toHaveCount(1);
  await panel.locator("[data-discussion-input]").fill("why is that?");
  await panel.locator("[data-discussion-send]").click();
  await expect(panel.locator("[data-quote-chip]")).toHaveCount(0);
  await expect(panel.locator("[data-thread-user] blockquote").last()).toContainText("discussion answer");
  const turnsOf = async (text: string): Promise<{ text: string; quotes: { text: string; source: string }[] }[]> => {
    const turns = (await (await request.get(`${STUB}/__test/discussion-turns`)).json()) as { text: string; quotes: { text: string; source: string }[] }[];
    return turns.filter((t) => t.text === text);
  };
  await expect.poll(async () => (await turnsOf("why is that?")).length).toBeGreaterThan(0);
  const hello = (await turnsOf("hello")).at(-1);
  expect(hello?.quotes[0]?.source).toContain("(pr-review-report)");
  const last = (await turnsOf("why is that?")).at(-1);
  expect(last?.quotes).toHaveLength(1);
  expect(last?.quotes[0]?.source).toBe("discussion answer");
});

// AC-M40-13: New conversation (confirmed) clears the panel to a fresh conversation; earlier messages are kept and noted.
test("AC-M40-13: New conversation starts afresh after a confirm", async ({ page }) => {
  const panel = await openPanel(page, "kbd-note");
  await panel.locator("[data-discussion-input]").fill("first");
  await panel.locator("[data-discussion-send]").click();
  await expect(panel.locator("[data-thread-user]")).toHaveCount(1);
  await panel.getByRole("button", { name: "New conversation" }).click();
  await page.locator("[data-discussion-reset-confirm]").click();
  await expect(panel.locator("[data-thread-user]")).toHaveCount(0);
  await expect(panel.locator("[data-earlier-conversations]")).toBeVisible();
  await panel.locator("[data-discussion-input]").fill("fresh");
  await panel.locator("[data-discussion-send]").click();
  await expect(panel.locator("[data-thread-user]")).toHaveCount(1);
  await expect(panel.locator("[data-thread-user]")).toContainText("fresh");
});

// AC-M40-14: Maximize covers the content area right of the navbar (navbar and header visible); Restore brings back the
// side width; keyboard-accessible; the state persists across a reload.
test("AC-M40-14: maximize and restore the discussion", async ({ page }) => {
  const panel = await openPanel(page, "fb-item");
  const side = (await panel.boundingBox())!;
  await page.getByRole("button", { name: "Maximize discussion" }).click();
  const nav = (await page.locator(".mantine-AppShell-navbar").boundingBox())!;
  await expect(panel).toHaveAttribute("data-maximized", "true");
  const max = (await panel.boundingBox())!;
  expect(Math.abs(max.x - (nav.x + nav.width))).toBeLessThan(2);
  await expect(page.locator(".mantine-AppShell-navbar")).toBeVisible();
  await expect(page.locator(".mantine-AppShell-header")).toBeVisible();
  await page.reload();
  await expect(page.locator("[data-discussion-panel]")).toHaveAttribute("data-maximized", "true");
  const restore = page.getByRole("button", { name: "Restore discussion" });
  await restore.focus();
  await page.keyboard.press("Enter");
  await expect(page.locator("[data-discussion-panel]")).toHaveAttribute("data-maximized", "false");
  expect(Math.abs((await page.locator("[data-discussion-panel]").boundingBox())!.width - side.width)).toBeLessThan(2);
});

// AC-M40-15: Enter sends, Shift+Enter adds a line.
test("AC-M40-15: Enter sends, Shift+Enter is a newline", async ({ page }) => {
  const panel = await openPanel(page, "fb-item-2");
  const input = panel.locator("[data-discussion-input]");
  await input.fill("line one");
  await input.press("Shift+Enter");
  await input.pressSequentially("line two");
  await expect(input).toHaveValue("line one\nline two");
  await expect(panel.locator("[data-thread-user]")).toHaveCount(0);
  await input.press("Enter");
  await expect(panel.locator("[data-thread-user]")).toHaveCount(1);
  await expect(input).toHaveValue("");
  await expect(panel.getByText("Enter to send · Shift+Enter for a new line")).toBeVisible();
});
