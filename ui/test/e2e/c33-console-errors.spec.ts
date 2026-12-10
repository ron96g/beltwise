// Browser acceptance tests for the console's error handling (C33). A deleted item and a failing control plane render
// the console's own views, not Next's error page. The `consoleErrors` fixture fails the test on any console error.
import { expect, test } from "./fixtures";

// AC-C33-5: opening an item that no longer exists (the UI API answers 404) shows the not-found view with a way back —
// not Next's error page. The document itself is a 404, so the browser logs its own resource message; the test allows
// exactly that one and asserts nothing else reached the console.
test.describe("a deleted item", () => {
  test.use({ allowConsoleErrors: true });

  test("AC-C33-5: a deleted item shows the not-found view", async ({ page, consoleErrors }) => {
    await page.goto("/items/does-not-exist");

    await expect(page.getByRole("heading", { name: "Not found", level: 1 })).toBeVisible();
    await expect(page.getByText(/may have been deleted or renamed/)).toBeVisible();
    // The page's own way back (the navbar also has a "Work items" link, so this one is matched exactly).
    await expect(page.getByRole("link", { name: "← Work items", exact: true })).toBeVisible();
    // Next's default error page never appears.
    await expect(page.getByText("Application error")).toHaveCount(0);
    expect(consoleErrors.filter((e) => !/Failed to load resource/.test(e))).toEqual([]);
  });
});

// AC-C33-6: a failing read (the UI API answers 5xx) shows the console's error view with the upstream reason and a way
// to retry — not Next's error page.
test("AC-C33-6: a failing read shows the error view with the reason and a retry", async ({ page }) => {
  await page.goto("/items/server-error");

  await expect(page.getByRole("heading", { name: "Something went wrong", level: 1 })).toBeVisible();
  await expect(page.getByText(/the control plane is unavailable/)).toBeVisible();
  await expect(page.getByRole("link", { name: "Try again" })).toBeVisible();
  await expect(page.getByText("Application error")).toHaveCount(0);
});
