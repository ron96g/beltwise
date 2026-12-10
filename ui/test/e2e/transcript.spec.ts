// Browser acceptance test for the transcript viewer (ADR-0109, ADR-0106 §1, ADR-0080 §8, ADR-0112 §1). It proves
// AC-M7-3: the factory-observed record and the runtime-reported events are kept separate with role labels, and the
// selected run's transcript is shown. The transcript lives on the item view's Activity tab (ADR-0190).

import { expect, test } from "./fixtures";

// AC-M7-3: the transcript viewer keeps the factory-observed record and the runtime-reported events separate with role
// labels, and renders the transcript of the selected run.
test("AC-M7-3: the transcript viewer keeps observed and reported separate and shows the selected run", async ({
  page,
}) => {
  // The default selection is the item's first run.
  await page.goto("/items/gated-item");
  await page.locator("[data-item-tab='activity']").click();

  await expect(page.getByText("Transcript · gated-item-implement-r1")).toBeVisible();

  // The two records are separate, labelled regions, each with its own role labels and verbatim content.
  const observed = page.getByRole("region", { name: "Observed (factory)" });
  const reported = page.getByRole("region", { name: "Reported (runtime)" });
  await expect(observed).toBeVisible();
  await expect(reported).toBeVisible();
  await expect(observed.getByText("model", { exact: true })).toBeVisible();
  await expect(reported.getByText("assistant", { exact: true })).toBeVisible();
  await expect(observed.getByText("called tier:fast")).toBeVisible();
  await expect(reported.getByText("implemented the change")).toBeVisible();

  // Selecting another run shows that run's transcript.
  await page.getByRole("link", { name: "gated-item-review-r1" }).first().click();
  await expect(page).toHaveURL(/run=gated-item-review-r1/);

  // The client-side navigation may or may not keep the Activity tab; select it if it is not.
  const activity = page.locator("[data-item-tab='activity']");
  if ((await activity.getAttribute("data-active")) !== "true") {
    await activity.click();
  }
  await expect(page.getByText("Transcript · gated-item-review-r1")).toBeVisible();
  await expect(page.getByText("reviewing the change")).toBeVisible();
  await expect(page.getByText("waiting for approval")).toBeVisible();
});
