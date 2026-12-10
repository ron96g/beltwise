// Browser acceptance tests for M36 — see what is happening now (ADR-0152).

import { expect, test } from "./fixtures";

// AC-M36-6: the Now strip shows the running agent and checks with elapsed time and latest activity, warns about a
// silent check, and Watch live on a check opens its live log that grows as new output arrives (follow mode).
test("AC-M36-6: the Now strip and a live check log", async ({ page }) => {
  await page.goto("/items/now-item");
  const strip = page.locator("[data-now-strip]");
  await expect(strip.locator("[data-now-line='now-item-implement-test-r2']")).toContainText(
    /agent tester · step test · unit U1 · \d+m \d\ds · 14 model calls · last: tool bash \d+(s|m \d\ds) ago/,
  );
  await expect(strip.locator("[data-now-line='now-item-build']")).toContainText("check controlplane/build · changed [spectre] · unit U1");
  await expect(strip.locator("[data-now-line='now-item-lint'] [data-now-stale]")).toContainText(/no output for \d+m/);
  await expect(strip.locator("[data-now-line='now-item-build'] [data-now-stale]")).toHaveCount(0);

  await expect(strip.locator("[data-now-line='now-item-build']")).toContainText(/last output \d+s ago/);
  await strip.locator("[data-watch-live='now-item-build']").click();
  const log = page.locator("[data-check-log]");
  await expect(log).toContainText("go: downloading go1.26.11");
  await expect(log).toContainText("building module 1");
  await expect(log).toContainText("building module 3", { timeout: 10_000 });
  await expect(page.getByRole("switch", { name: "Follow" })).toBeChecked();
  await expect(page.locator("[data-check-log-phase]")).toContainText("Running · live");
});

// AC-M36-7: Watch live on a running agent opens the run inspector in follow mode with the elapsed time and the
// current tool call highlighted.
test("AC-M36-7: watch a running agent live", async ({ page }) => {
  await page.goto("/items/now-item");
  // The relative times appear once the page is hydrated (the strip's clock starts on the client).
  await expect(page.locator("[data-now-line='now-item-implement-test-r2']")).toContainText(/\d+m \d\ds/);
  await page.locator("[data-watch-live='now-item-implement-test-r2']").click();
  const drawer = page.getByRole("dialog");
  await expect(drawer.locator("[data-follow-mode]")).toContainText(/Following live · \d+m \d\ds elapsed/);
  await expect(drawer.locator("[data-current-tool]")).toContainText("go test ./...");
});
