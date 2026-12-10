// Browser acceptance tests for the phase-centric item view (ADR-0112, ADR-0109, ADR-0100). Each test names the criterion
// it proves: AC-M13-1 (Markdown for the selected phase's artifact and the item's description/context), AC-M13-2 (the
// clickable phase row with per-phase status and switching), AC-M13-3 (one main artifact per phase with a minimal status,
// or an empty state). They run against the hermetic stub UI API, whose `phase-item` workflow has four phases with a
// completed earlier phase.

import { expect, test } from "./fixtures";

// AC-M13-2: the item view presents the workflow's phases as a clickable top row with per-phase status, and selecting a
// phase switches the view to that phase — including a completed phase while the item is active in another.
test("AC-M13-2: the phase row shows each phase's status and selecting a phase switches the view", async ({ page }) => {
  await page.goto("/items/phase-item");

  const row = page.getByRole("tablist", { name: "Workflow phases" });
  await expect(row).toBeVisible();
  for (const [name, status] of [
    ["inception", "done"],
    ["construction", "done"],
    ["verification", "active"],
    ["ship", "upcoming"],
  ] as const) {
    await expect(page.getByRole("tab", { name: `${name}: ${status}` })).toBeVisible();
  }

  // The default selection is the item's current phase (its stage `code-review` is in `verification`).
  await expect(page.locator('[data-phase="verification"]')).toBeVisible();

  // Selecting a completed phase switches the view to it, while the item is active in another phase.
  await page.getByRole("tab", { name: "inception: done" }).click();
  await expect(page.getByRole("tab", { name: "inception: done" })).toHaveAttribute("aria-selected", "true");
  await expect(page.locator('[data-phase="inception"]')).toBeVisible();
  await expect(page.getByRole("heading", { name: "Findings" })).toBeVisible();
});

// AC-M13-1: the item view renders Markdown (GFM: headings, lists, tables, code) for the selected phase's main artifact
// and the item's description/context.
test("AC-M13-1: the phase's artifact and the item's description/context render as Markdown", async ({ page }) => {
  await page.goto("/items/phase-item");
  await page.getByRole("tab", { name: "inception: done" }).click();

  // The phase's artifact: a heading, a list and a table, not raw text.
  const artifact = page.locator('[data-phase="inception"]');
  await expect(artifact.getByRole("heading", { name: "Findings", level: 1 })).toBeVisible();
  await expect(artifact.locator("ul li")).toHaveCount(2);
  await expect(artifact.locator("table")).toBeVisible();

  // The item's description and context, rendered as prose behind a disclosure.
  await page.locator("[data-item-tab='activity']").click();
  await page.getByRole("button", { name: /Description & context/ }).click();
  await expect(page.getByRole("heading", { name: "Intent", level: 1 })).toBeVisible();
  // The description's own table renders as a table (the phase's artifact table is asserted above); other panels on the
  // page have their own tables, so this is scoped to the description's cell rather than a global count.
  await expect(page.getByText("small", { exact: true })).toBeVisible();
  await expect(page.locator("pre code")).toContainText("rover run"); // a fenced code block in the context

  // A ```mermaid block renders as a diagram (an SVG), not as raw code.
  await expect(page.locator(".sf-markdown svg").first()).toBeVisible();
});

// AC-M13-3: each phase's view shows one main artifact (the phase's primary run result, or its check evidence) with a
// minimal status, and an explicit empty state when the phase has produced nothing.
test("AC-M13-3: each phase shows one main artifact with a minimal status, or an empty state", async ({ page }) => {
  await page.goto("/items/phase-item");

  // The current phase (verification) has no agent run: it shows the check evidence behind the item's gate.
  const verification = page.locator('[data-phase="verification"]');
  await expect(verification.getByText("check unit-tests")).toBeVisible();
  await expect(verification.getByText("ok: 3 tests passed")).toBeVisible();

  // A completed phase shows its primary run result.
  await page.getByRole("tab", { name: "construction: done" }).click();
  await expect(page.locator('[data-phase="construction"]').getByText("The change is in.")).toBeVisible();

  // A phase that has produced nothing shows an explicit empty state.
  await page.getByRole("tab", { name: "ship: upcoming" }).click();
  await expect(page.locator('[data-phase="ship"]').getByText("Nothing produced in this phase yet.")).toBeVisible();
});
