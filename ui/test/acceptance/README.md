# UI acceptance tests

Render-based tests for the read-only dashboard. Since ADR-0109 these are **unit** tests, not the acceptance proof: the
console's acceptance criteria are proven in a **real browser** by the Playwright suite in `ui/test/e2e/` (ADR-0109 §1).
These stay because they are fast and pin the presentational components.

- File: `test/acceptance/<area>.test.ts`
- Name: `test("AC-<item>-<n>: <statement>", …)`
- Run: `npm test` (the script includes `test/**/*.test.ts`).

They render the pure presentational components with representative API data via `react-dom/server`'s
`renderToStaticMarkup` — no browser, no network — and assert what the dashboard shows.
