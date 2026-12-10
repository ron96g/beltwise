# Data-plane acceptance tests

Acceptance tests for the data plane (proof-based verification, ADR-0100). Each test names the criterion it proves.

- File: `test/acceptance/<area>.test.ts`
- Name: `test("AC-<item>-<n>: <statement>", …)`
- Run: `npm test` (the script includes `test/**/*.test.ts`).

These exercise the public surface — the session, the runner, the boundary — not the implementation. Unit tests live
beside the code under `src/`.
