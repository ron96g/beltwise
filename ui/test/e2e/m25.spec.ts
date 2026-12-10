// Browser acceptance tests for M25 — the human acts in the console (ADR-0135).

import { expect, test } from "./fixtures";

const STUB = "http://127.0.0.1:3199";

// AC-M25-6: an item waiting at a gate shows an "Action required" panel with the gate, its criteria, the approvers (not
// enforced), the artifacts under review and what approve / reject do; the items list and the header flag it.
test("AC-M25-6: the action panel shows the gate, criteria, what to review and the routes", async ({ page }) => {
  await page.goto("/");
  await expect(page.locator("[data-action-required-badge]").first()).toBeVisible();
  await expect(page.getByRole("banner").locator("[data-action-count]")).toContainText("need you");

  await page.goto("/items/verdict-approve");
  const panel = page.locator("[data-action-required]");
  await expect(panel.getByRole("heading", { name: /Action required: review and decide “review-verdict”/ })).toBeVisible();
  await expect(panel.locator("[data-criteria]").getByRole("checkbox")).toHaveCount(2);
  await expect(panel.locator("[data-approver-note]")).toContainText("tech-lead");
  // ADR-0209 §2: the covered artifacts are tabs, one document at a time.
  await page.locator("[data-action-required] [data-review-tab='research-notes']").click();
  await expect(panel.locator('[data-review-artifact="research-notes"]')).toContainText("The listener edge is new.");
  await page.locator("[data-action-required] [data-review-tab='pr-review-report']").click();
  await expect(panel.locator('[data-review-artifact="pr-review-report"]')).toContainText("Verdict: accepted");
  await expect(panel.locator("[data-routes]")).toContainText("Approve goes to “publish-review”");
  await expect(panel.locator("[data-routes]")).toContainText("Reject goes to “analyze”");
  await expect(panel.getByRole("button", { name: /^Reject/ })).toBeDisabled();

  // The artifact's producing run opens in the run inspector.
  await panel.getByText("produced by verdict-approve-analyze-review-change-r1").first().click();
  await expect(page.getByRole("dialog").getByText("Run verdict-approve-analyze-review-change-r1")).toBeVisible();
});

// AC-M25-7: approve and reject post through the same-origin write seam after a confirm, and the view moves.
test("AC-M25-7: approve and reject flows post after a confirm and the view re-renders", async ({ page, request }) => {
  await page.goto("/items/verdict-approve");
  let panel = page.locator("[data-action-required]");
  await panel.getByRole("checkbox").first().check();
  await panel.getByRole("button", { name: /^Approve/ }).click();
  const posted = page.waitForRequest((r) => r.method() === "POST" && r.url().endsWith("/api/ui/api/v1/approvals/verdict-approve-review-verdict-r2/decision"));
  await page.getByRole("dialog").getByRole("button", { name: "Confirm approve" }).click();
  expect((await posted).postDataJSON()).toMatchObject({ decision: "approve", criteria: ["Findings are correct, cited and about this pull request's diff"] });
  await expect(page.getByText("moved to publish-review", { exact: true })).toBeVisible();
  await expect(page.locator("[data-action-required]")).toHaveCount(0);

  await page.goto("/items/verdict-reject");
  panel = page.locator("[data-action-required]");
  await panel.getByLabel("Reason (required to reject)").fill("The finding about the listener edge is wrong.");
  await panel.getByRole("button", { name: /^Reject/ }).click();
  await page.getByRole("dialog").getByRole("button", { name: "Confirm reject" }).click();
  await expect(page.getByText("moved to analyze", { exact: true })).toBeVisible();
  const decisions = await (await request.get(`${STUB}/__test/decisions`)).json();
  expect(decisions).toContainEqual(
    expect.objectContaining({ approval: "verdict-reject-review-verdict-r2", decision: "reject", reason: "The finding about the listener edge is wrong." }),
  );
});

// AC-M25-8: an item blocked on questions shows them with an answer form that posts the answers.
test("AC-M25-8: a clarification is answered from the console", async ({ page }) => {
  await page.goto("/items/ask-item");
  const panel = page.locator("[data-clarification]");
  await expect(panel.getByLabel("Which repository?")).toBeVisible();
  await expect(panel.getByRole("button", { name: "Send answers" })).toBeDisabled();
  await panel.getByLabel("Which repository?").fill("repo-a");
  await panel.getByLabel("Which branch?").fill("main");
  const posted = page.waitForRequest((r) => r.method() === "POST" && r.url().endsWith("/clarifications/ask-item-classify-r1/answers"));
  await panel.getByRole("button", { name: "Send answers" }).click();
  expect((await posted).postDataJSON()).toEqual({ answers: ["repo-a", "main"] });
  await expect(page.getByText("answers received", { exact: true })).toBeVisible();
  await expect(page.locator("[data-clarification]")).toHaveCount(0);
});
