// Browser acceptance tests for the resource browser (M22, ADR-0130 §2). It proves AC-M22-3: the navbar lists one entry
// per CRD with a live count badge, and a kind's list and a resource's detail (with its YAML and an Agent's prompt)
// render.

import { expect, test } from "./fixtures";

// AC-M22-3: the console's navbar lists one entry per CRD in sections with a live count badge.
test("AC-M22-3: the navbar lists every kind in sections with a live count badge", async ({ page }) => {
  await page.goto("/");

  const nav = page.getByRole("navigation");
  // The sections v1 uses: Work, Definitions, Integrations.
  await expect(nav.getByText("Work", { exact: true })).toBeVisible();
  await expect(nav.getByText("Definitions", { exact: true })).toBeVisible();
  await expect(nav.getByText("Integrations", { exact: true })).toBeVisible();

  // An entry per kind, across the three sections.
  for (const label of [
    "Work items",
    "Agent runs",
    "Workspaces",
    "Checks",
    "Artifacts",
    "Approvals",
    "Clarifications",
    "Feedback",
    "Outbox",
    "Workflows",
    "Agents",
    "Skills",
    "Artifact types",
    "Role mappings",
    "Repositories",
    "Sources",
    "Model providers",
    "Sandbox profiles",
  ]) {
    // Exact label (optionally followed by its live count badge, whose aria-label repeats the label).
    const escaped = label.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
    await expect(nav.getByRole("link", { name: new RegExp(`^${escaped}(?: \\d+(?: ${escaped})?)?$`) })).toBeVisible();
  }

  // A live count badge per kind (the stub has four work items).
  await expect(page.getByLabel("4 Work items")).toBeVisible();
});

// AC-M22-3: a kind's list renders, and a WorkItem row links to its item page.
test("AC-M22-3: a kind's list renders", async ({ page }) => {
  await page.goto("/resources/agents");
  await expect(page.getByRole("heading", { name: "Agent" })).toBeVisible();
  await expect(page.getByRole("link", { name: "planner" })).toBeVisible();
  await expect(page.getByRole("link", { name: "developer" })).toBeVisible();

  // The WorkItem list links each row to its item page (not the generic resource detail).
  await page.goto("/resources/workitems");
  await expect(page.getByRole("link", { name: "demo-item" })).toHaveAttribute("href", "/items/demo-item");
});

// AC-M22-3: a resource's detail shows its YAML and, for an Agent, its authored prompt.
test("AC-M22-3: a resource detail shows the YAML and the Agent's prompt", async ({ page }) => {
  await page.goto("/resources/agents/planner");

  await expect(page.getByRole("heading", { name: "planner", exact: true })).toBeVisible();
  // The kind badge and the authored body (the Prompt / body tab is the default when a body exists).
  await expect(page.getByText("Agent", { exact: true })).toBeVisible();
  await expect(page.getByText("You plan the work before anyone writes code.")).toBeVisible();

  // The YAML tab shows the resource's YAML.
  await page.getByRole("tab", { name: "YAML" }).click();
  await expect(page.getByText("apiVersion: factory.ai-dlc.io/v1alpha1")).toBeVisible();
  await expect(page.getByText(/kind: Agent/)).toBeVisible();
});
