// Browser acceptance tests for M35 — feedback through Rivet (ADR-0148). The stub model is scripted.

import type { Page } from "@playwright/test";

import { expect, test } from "./fixtures";

const STUB = "http://127.0.0.1:3199";

async function ask(page: Page, text: string) {
  const panel = page.getByLabel("Assistant chat");
  if ((await panel.count()) === 0) await page.getByRole("button", { name: "Open assistant" }).click();
  await panel.getByPlaceholder("Ask Rivet…").fill(text);
  await panel.getByRole("button", { name: "Send" }).click();
  return panel;
}

// AC-M35-4: Rivet turns a request into one proposal card of anchored notes (artifact type + stage, the quote, an
// editable comment); the human edits one and adds them as drafts — they appear in the feedback bar at once, marked via
// rivet; then submit_feedback previews what submitting will do and the drafts, and Confirm posts the submit.
test("AC-M35-4: a proposal of anchored notes becomes drafts, then a previewed submit", async ({ page, request }) => {
  const posts: { path: string; via?: string }[] = [];
  page.on("request", (r) => {
    if (r.method() === "POST" && r.url().includes("/api/ui/")) posts.push({ path: new URL(r.url()).pathname, via: r.headers()["x-factory-via"] });
  });
  await page.goto("/items/fb-item");
  const panel = await ask(page, "please change the plan and the report");
  const card = panel.locator("[data-feedback-proposal]");
  await expect(card).toContainText("2 feedback notes for fb-item");
  await expect(card.locator("[data-proposed-note]")).toHaveCount(2);
  await expect(card.locator("[data-proposed-note='0']")).toContainText("implementation-plan · stage analyze");
  await expect(card.locator("[data-proposed-note='0'] blockquote")).toHaveText("Ship listeners");
  expect(posts).toEqual([]);
  await card.getByLabel("Comment 2").fill("Name the consumer edge.");
  await card.getByRole("button", { name: "Add as drafts" }).click();
  await expect(card.locator("[data-proposal-state]")).toContainText("Added as drafts");
  await expect(page.locator("[data-feedback-bar] [data-feedback-count]")).toHaveText("2 draft notes");
  await expect(card.getByRole("button", { name: "Show in page" }).first()).toBeVisible();
  expect(posts.filter((p) => p.path.endsWith("/feedback")).map((p) => p.via)).toEqual(["rivet", "rivet"]);
  const detail = await (await request.get(`${STUB}/api/v1/workitems/fb-item`)).json();
  expect(detail.feedback.map((f: { comment: string }) => f.comment)).toContain("Name the consumer edge.");

  await ask(page, "submit my feedback");
  const submit = panel.locator("[data-submit-card]");
  await expect(submit.locator("[data-submit-plan]")).toContainText("Submit will");
  await expect(submit.locator("[data-submit-draft]")).toHaveCount(2);
  await submit.getByRole("button", { name: "Confirm submit" }).click();
  await expect(submit).toContainText("Submitted:");
  await expect(panel.getByText("Submitted.", { exact: true })).toBeVisible();
  expect(posts.filter((p) => p.path.endsWith("/feedback/submit"))).toEqual([{ path: "/api/ui/api/v1/workitems/fb-item/feedback/submit", via: "rivet" }]);
});

// AC-M35-5: Cancel on the proposal and on the submit card posts nothing; a non-verbatim quote is refused by the route
// and Rivet re-anchors it (the card shows only the repaired note).
test("AC-M35-5: cancel posts nothing and a non-verbatim quote is repaired", async ({ page }) => {
  const posts: string[] = [];
  page.on("request", (r) => {
    if (r.method() === "POST" && r.url().includes("/api/ui/")) posts.push(r.url());
  });
  await page.goto("/items/fb-item-2");
  const panel = await ask(page, "change the plan badly");
  await expect(panel.locator("[data-feedback-repair]")).toContainText("the quote is not verbatim in fb-item-2-plan");
  const card = panel.locator("[data-feedback-proposal]");
  await expect(card).toContainText("1 feedback note for fb-item-2");
  await expect(card.locator("blockquote")).toHaveText("Ship listeners");
  await card.getByRole("button", { name: "Cancel" }).click();
  await expect(card.locator("[data-proposal-state]")).toHaveText("Cancelled — nothing was created.");

  await ask(page, "submit my feedback now");
  const submit = panel.locator("[data-submit-card]");
  await expect(submit).toContainText("There are no draft notes to submit.");
  await submit.getByRole("button", { name: "Cancel" }).click();
  await expect(submit).toContainText("Cancelled — nothing was sent.");
  expect(posts).toEqual([]);
});
