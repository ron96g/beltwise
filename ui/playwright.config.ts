// The console's browser acceptance suite (ADR-0109). It drives the built Next app in Chromium against a hermetic stub
// UI API: no cluster, no control plane, no real model. These specs are the acceptance tests for the console's criteria
// (AC-M6-3, AC-M7-1..4, AC-M8-1..3, AC-M9-1..3, AC-M10-1..3); the render-based tests stay as fast unit tests.
//
// Chromium is Playwright's own install (`npx playwright install chromium`), or PLAYWRIGHT_CHROMIUM when a host keeps a
// different build (ADR-0109 §2).

import { defineConfig, devices } from "@playwright/test";

const APP_PORT = 3100;
const STUB_PORT = 3199;

// PLAYWRIGHT_CHROMIUM names an executable; unset, Playwright resolves its default install. `--no-sandbox` is required
// in a container.
const CHROMIUM = process.env.PLAYWRIGHT_CHROMIUM || undefined;

export default defineConfig({
  testDir: "test/e2e",
  fullyParallel: true,
  forbidOnly: !!process.env.CI,
  retries: 0,
  reporter: process.env.CI ? "github" : "list",
  timeout: 30_000,
  expect: { timeout: 10_000 },
  use: {
    baseURL: `http://127.0.0.1:${APP_PORT}`,
    headless: true,
    trace: "off",
    launchOptions: {
      executablePath: CHROMIUM,
      args: ["--no-sandbox"],
    },
    ...devices["Desktop Chrome"],
  },
  webServer: [
    {
      // The stub UI API + model proxy (ADR-0109 §2): the console's read-only data and a canned chat stream.
      command: "node test/e2e/stub-api.mjs",
      url: `http://127.0.0.1:${STUB_PORT}/api/v1/workitems`,
      reuseExistingServer: !process.env.CI,
      timeout: 30_000,
    },
    {
      // The Next app built for production and pointed at the stub (ADR-0109 §2). It never reaches a real control plane.
      command: `npm run build && npm run start -- -p ${APP_PORT}`,
      url: `http://127.0.0.1:${APP_PORT}`,
      reuseExistingServer: !process.env.CI,
      timeout: 180_000,
      env: {
        FACTORY_UI_API: `http://127.0.0.1:${STUB_PORT}`,
        FACTORY_MODEL_PROXY: `http://127.0.0.1:${STUB_PORT}`,
      },
    },
  ],
});
