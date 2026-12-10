// Shared Playwright fixtures for the browser acceptance suite (ADR-0109 §4). The `consoleErrors` fixture is auto-used:
// it records every console error (and uncaught page error) and fails the test if any occurred, so a regression like the
// client-side CORS fetch or a duplicate WebMCP registration cannot slip through again.

import { expect, test as base } from "@playwright/test";

interface Fixtures {
  consoleErrors: string[];
  /** allowConsoleErrors lets a test that deliberately provokes a non-2xx document keep the browser's own resource-load
   * message (Chromium logs one for a 404/500 page); the test then asserts on `consoleErrors` itself. Off by default. */
  allowConsoleErrors: boolean;
}

export const test = base.extend<Fixtures>({
  allowConsoleErrors: [false, { option: true }],
  consoleErrors: [
    async ({ page, allowConsoleErrors }, use) => {
      const errors: string[] = [];
      page.on("console", (message) => {
        if (message.type() === "error") {
          errors.push(message.text());
        }
      });
      page.on("pageerror", (error) => {
        errors.push(String(error));
      });
      await use(errors);
      if (!allowConsoleErrors) {
        expect(errors, "the console must load with no console errors (ADR-0109 §4)").toEqual([]);
      }
    },
    { auto: true },
  ],
});

export { expect };
