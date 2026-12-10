// Browser acceptance tests for C18 — one generic loop: failed checks are retried with feedback (ADR-0156).

import { expect, test } from "./fixtures";

// AC-C18-7: a Blocked item (a loop used all its attempts) says so in Action required with its reason (Blocked counts
// as needing a human: lib/action.ts), shows the Unit's attempt chip and the stage's loop badge.
test("AC-C18-7: a blocked item, its attempt chip and loop badge are shown", async ({ page }) => {
  await page.goto("/items/blocked-item");
  await expect(page.locator("[data-blocked]")).toContainText("the loop on check failed used all 3 attempt(s)");
  await expect(page.locator("[data-attempt-chip='U2']").first()).toHaveText("attempt 4/4 · controlplane/build failed");
  await expect(page.locator("[data-loop='implement']").first()).toHaveText("loop 3/3");
});
