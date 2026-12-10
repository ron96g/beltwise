// Browser acceptance tests for M34 — diagrams are required in designs (ADR-0146).

import { expect, test } from "./fixtures";

// AC-M34-6: a domain-model's stage summary names its diagrams without drawing them (folding hides them); the stage's
// details render them as SVG, never as the raw source.
test("AC-M34-6: a domain-model's diagrams render as SVG in the details, not in the folded summary", async ({ page }) => {
  await page.goto("/items/design-item");
  await page.getByRole("tab", { name: /construction/i }).click();
  const summary = page.locator("[data-stage-summary=domain-model] [data-diagram-summary]");
  await expect(summary).toContainText("Domain model");
  await expect(summary).toContainText(/\d+ diagrams?/);
  await expect(summary.locator("svg")).toHaveCount(0);

  const card = page.locator("[data-card=stage-design]");
  if ((await card.getAttribute("data-open")) !== "true") {
    await card.getByRole("button", { name: /Expand stage design/ }).click();
  }
  await card.getByRole("button", { name: /Show details/ }).click();
  await expect(card.locator(".sf-markdown svg").first()).toBeVisible({ timeout: 15_000 });
  await expect(card).not.toContainText("classDiagram");

  await card.getByRole("button", { name: /Fold stage design/ }).click();
  for (const svg of await card.locator(".sf-markdown svg").all()) {
    await expect(svg).toBeHidden();
  }
});
