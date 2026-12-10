// Acceptance test for the app shell and auto-refresh (ADR-0108 §2, ADR-0106 §1, ADR-0100).
// Registry: acceptance/criteria.yaml (AC-M7-4).
import assert from "node:assert/strict";
import test from "node:test";
import { createElement as h } from "react";

import { AppShell, HeaderStatus } from "../../src/components/AppShell.tsx";
import { renderInProvider } from "./support.ts";

// AC-M7-4: every page renders inside a consistent app shell (brand and navigation) and the items list and item detail
// refresh automatically without a manual reload.
test("AC-M7-4: the app shell renders the brand and navigation and the auto-refresh control is present", () => {
  // The app shell: brand and navigation wrapping the page.
  const shell = renderInProvider(h(AppShell, { children: "page body" }));
  assert.match(shell, /Software Factory/); // the brand
  assert.match(shell, /mantine-AppShell-navbar/); // the navigation
  assert.match(shell, /href="\/"/); // the nav destination
  assert.match(shell, />Work items</); // the nav label
  assert.match(shell, /page body/); // the page renders inside it

  // The visible live-updates indicator is the header status (it replaced the interval auto-refresh, ADR-0133 §4, and
  // the per-page toggle, ADR-0194 §6).
  const on = renderInProvider(h(HeaderStatus, { online: true, live: "live", onToggle: () => {} }));
  assert.match(on, />Live</);
  assert.match(on, /aria-pressed="true"/);
  const off = renderInProvider(h(HeaderStatus, { online: true, live: "paused", onToggle: () => {} }));
  assert.match(off, />Paused</);
  assert.match(off, /aria-pressed="false"/);
  assert.match(renderInProvider(h(HeaderStatus, { online: false, live: "paused" })), />Offline</);
});
