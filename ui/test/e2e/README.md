# Browser acceptance tests

The console's acceptance tests, proven in a **real browser** (ADR-0109). A Playwright suite drives the **built** Next
app in Chromium against a **hermetic stub UI API** — no cluster, no control plane, no model.

- Config: `ui/playwright.config.ts` (starts the stub and `next build && next start` via `webServer`).
- Stub: `test/e2e/stub-api.mjs` (the read-only UI API JSON plus a canned chat stream).
- File: `test/e2e/<area>.spec.ts`; each test names the criterion it proves (`AC-<item>-<n>`).
- Run: `npm run test:e2e` (from `ui/`).

The `consoleErrors` fixture (`fixtures.ts`) fails any test that logs a console error, so a regression like a
client-side CORS fetch or a duplicate WebMCP registration cannot slip through (ADR-0109 §4).

The bundled Playwright Chromium is used via an explicit `executablePath` in the config: this host's system Chrome is a
snap stub, so `playwright install` is not run (ADR-0109 §2).
