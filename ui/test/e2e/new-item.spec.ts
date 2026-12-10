// Browser acceptance test for the New item button (M22, ADR-0130 §3). It proves AC-M22-5: the items page offers a New
// item button that opens a modal (Title, Description, Context, a Workflow select and a Repositories multiselect);
// submitting it creates a WorkItem through the console's write seam and navigates to the new item, and `/?new=<workflow>`
// opens the modal with that workflow preselected.

import { expect, test } from "./fixtures";

// AC-M22-5: the New item button opens the modal, offers only the API's workflows, creates an item and navigates to it.
test("AC-M22-5: the New item button opens the modal and creates an item", async ({ page }) => {
  await page.goto("/");
  await page.getByRole("button", { name: "New item" }).click();

  const modal = page.getByRole("dialog");
  await expect(modal).toBeVisible();
  await expect(modal.getByText("New work item")).toBeVisible();

  // The form's fields are present.
  await expect(modal.getByLabel("Title")).toBeVisible();
  await expect(modal.getByLabel("Description")).toBeVisible();
  await expect(modal.getByLabel("Repositories")).toBeVisible();

  // The workflow select offers only the API's offered workflows: the internal one is not offered.
  const workflow = modal.getByLabel("Workflow");
  await expect(workflow).toHaveValue("factory"); // the manual source's default
  await workflow.click();
  await expect(page.getByRole("option", { name: "story-refinement" })).toBeVisible();
  await expect(page.getByRole("option", { name: "factory-retrospective" })).toHaveCount(0);
  await page.keyboard.press("Escape");

  // Fill the form and submit; the console creates the item and navigates to its page.
  await modal.getByLabel("Title").fill("Neon transcript viewer");
  await modal.getByRole("button", { name: "Create" }).click();

  await expect(page).toHaveURL(/\/items\/neon-transcript-viewer-abc12$/);
  await expect(page.getByRole("heading", { name: "Neon transcript viewer" })).toBeVisible();
});

// AC-M22-5: `/?new=<workflow>` opens the modal with that workflow preselected.
test("AC-M22-5: /?new=<workflow> opens the modal with that workflow preselected", async ({ page }) => {
  await page.goto("/?new=story-refinement");
  const modal = page.getByRole("dialog");
  await expect(modal).toBeVisible();
  await expect(modal.getByLabel("Workflow")).toHaveValue("story-refinement");
});
