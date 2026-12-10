// Acceptance test for the v1-style console shell (ADR-0108 §2, ADR-0100).
// Registry: acceptance/criteria.yaml (AC-M9-1).
import assert from "node:assert/strict";
import test from "node:test";
import { createElement as h } from "react";

import { AppShell } from "../../src/components/AppShell.tsx";
import { renderInProvider } from "./support.ts";

// AC-M9-1: the console renders a Mantine AppShell with a side navbar of navigation links and a header showing the
// console's status in the upper right.
test("AC-M9-1: the console renders a Mantine AppShell with a side navbar and the header status in the upper right", () => {
  const html = renderInProvider(h(AppShell, { assistant: "ASSISTANT", children: "page body" }));

  // A Mantine AppShell frames the page: a header, a side navbar and the main area.
  assert.match(html, /mantine-AppShell-header/);
  assert.match(html, /mantine-AppShell-navbar/);
  assert.match(html, /mantine-AppShell-main/);
  assert.match(html, /page body/); // the page renders inside the shell
  assert.match(html, /ASSISTANT/); // the assistant slot is mounted on every page

  // The side navbar carries the console's navigation links.
  const navbar = html.slice(html.indexOf("mantine-AppShell-navbar"));
  assert.match(navbar, /href="\/"/);
  assert.match(navbar, />Work items</);

  // The header shows the brand on the left and the console's status in the upper right (space-between), plus the
  // light/dark toggle.
  const header = html.slice(html.indexOf("mantine-AppShell-header"), html.indexOf("mantine-AppShell-navbar"));
  assert.match(header, /Software Factory/); // the brand
  assert.match(header, /--group-justify:space-between/); // status pushed to the upper right
  assert.match(header, /Live/); // the console's status indicator
  assert.match(header, /Switch to dark/); // the colour-scheme toggle
});
