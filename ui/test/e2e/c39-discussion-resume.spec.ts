// Browser acceptance tests for C39 — a discussion survives a relaunch (ADR-0213).

import { expect, test } from "./fixtures";

const STUB = "http://127.0.0.1:3199";

// AC-C39-8: after the session is relaunched (idle timeout, restart) and the page reloaded, the conversation is still
// shown, a "session resumed" note marks where the agent was primed with it, and the panel says the session is starting.
test("AC-C39-8: the thread survives a relaunch and a reload, with a session-resumed note", async ({ page, request }) => {
  await page.goto("/items/resume-item");
  await page.locator("[data-discuss-button]").click();
  const panel = page.locator("[data-discussion-panel]");
  await expect(panel.locator("[data-discussion-phase]")).toHaveText("Ready");
  await panel.locator("[data-discussion-input]").fill("Why does foo.go return early?");
  await panel.locator("[data-discussion-send]").click();
  await expect(panel.locator("[data-thread-assistant]").last().locator("strong")).toHaveText("returns early");

  expect((await request.post(`${STUB}/__test/discussion-relaunch`, { data: { name: "resume-item-discussion" } })).ok()).toBeTruthy();
  await page.reload();
  await expect(panel).toBeVisible();
  await expect(panel.locator("[data-thread-user]")).toContainText("Why does foo.go return early?");
  await expect(panel.locator("[data-thread-resumed]")).toContainText("Session resumed — the agent was given the 2 earlier messages");
  await expect(panel.locator("[data-thread-resumed]")).toContainText("abc123def456 to fed987cba654");
  await expect(panel.locator("[data-discussion-resuming]")).toBeVisible();
  await expect(panel.locator("[data-earlier-conversations]")).toHaveCount(0);
});
