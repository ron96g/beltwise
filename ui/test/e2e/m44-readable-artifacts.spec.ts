// Browser acceptance tests for M44 — readable artifacts and a two-column decision card (ADR-0209).

import type { Page } from "@playwright/test";

import { expect, test } from "./fixtures";

const ITEM = "/items/m44-item";
const report = '[data-action-required] [data-review-artifact="pr-review-report"]';

/** scrollTraps lists the elements under `root` that scroll on their own (overflow-y auto/scroll with hidden content). */
const scrollTraps = (page: Page, root: string) =>
  page.evaluate((root) => {
    const out: string[] = [];
    for (const el of document.querySelectorAll(`${root}, ${root} *`)) {
      const oy = getComputedStyle(el).overflowY;
      if ((oy === "auto" || oy === "scroll") && el.scrollHeight > el.clientHeight + 1) out.push(el.outerHTML.slice(0, 80));
    }
    return out;
  }, root);

test("AC-M44-1: an artifact has no inner scroll area; a long one is a preview, a short one renders in full", async ({ page }) => {
  await page.setViewportSize({ width: 1600, height: 900 });
  await page.goto(ITEM);
  await expect(page.locator(`${report} .sf-markdown`)).toContainText("Review report");
  expect(await scrollTraps(page, "[data-review]")).toEqual([]);
  expect(await scrollTraps(page, "[data-artifact-preview]")).toEqual([]);
  const toggle = page.locator(`${report} [data-read-full]`);
  await expect(toggle).toHaveAttribute("aria-expanded", "false");
  const box = await page.locator(`${report} .sf-preview`).boundingBox();
  expect(box!.height).toBeLessThan(300);

  // A short artifact renders fully, without the toggle.
  await page.goto("/items/m44-short");
  await expect(page.locator('[data-review-artifact="pr-review-report"] .sf-markdown')).toContainText("the schema is consistent");
  await expect(page.locator("[data-action-required] [data-read-full]")).toHaveCount(0);
});

test("AC-M44-2: Read full expands the artifact inline at its natural height and Collapse returns to the toggle", async ({ page }) => {
  await page.setViewportSize({ width: 1600, height: 900 });
  await page.goto(ITEM);
  const toggle = page.locator(`${report} [data-read-full]`);
  const clipId = await toggle.getAttribute("aria-controls");
  await toggle.click();
  await expect(toggle).toHaveAttribute("aria-expanded", "true");
  const clip = page.locator(`[id="${clipId}"]`);
  const { scroll, client } = await clip.evaluate((el) => ({ scroll: el.scrollHeight, client: el.clientHeight }));
  expect(client).toBeGreaterThan(1500);
  expect(scroll).toBe(client);
  const end = page.locator(report).getByText("The end of Review report.");
  await end.scrollIntoViewIfNeeded();
  await expect(end).toBeInViewport();
  await toggle.click();
  await expect(toggle).toHaveAttribute("aria-expanded", "false");
  await expect(toggle).toBeInViewport();
  await expect(toggle).toBeFocused();
});

test("AC-M44-3: the covered artifacts are tabs, the final one first, one document at a time", async ({ page }) => {
  await page.setViewportSize({ width: 1600, height: 900 });
  await page.goto(ITEM);
  const tabs = page.locator("[data-action-required] [role='tab']");
  await expect(tabs).toHaveText(["pr-review-report", "pr-explanation", "research-notes"]);
  await expect(tabs.first()).toHaveAttribute("aria-selected", "true");
  await expect(page.locator("[data-action-required] [role='tabpanel']:visible")).toHaveCount(1);
  await page.locator("[data-review-tab='research-notes']").click();
  await expect(page.locator('[data-review-artifact="research-notes"] .sf-markdown')).toContainText("Research notes");
  await expect(page.locator(`${report}:visible`)).toHaveCount(0);
  // Keyboard: the arrow keys move between the tabs.
  await page.keyboard.press("ArrowLeft");
  await expect(page.locator("[data-review-tab='pr-explanation']")).toHaveAttribute("aria-selected", "true");
});

test("AC-M44-4: the decision panel stays in the viewport while the expanded artifact is read", async ({ page }) => {
  await page.setViewportSize({ width: 1600, height: 900 });
  await page.goto(ITEM);
  await expect(page.locator(`${report} [data-read-full]`)).toBeVisible();
  const panel = page.locator("[data-decision-panel]");
  const review = await page.locator("[data-action-required] [data-review]").boundingBox();
  const side = await panel.boundingBox();
  expect(side!.x).toBeGreaterThan(review!.x + review!.width - 1);
  await page.locator(`${report} [data-read-full]`).click();
  for (const text of ["Section 7", "The end of Review report."]) {
    await page.locator(report).getByText(text, { exact: false }).first().scrollIntoViewIfNeeded();
    await expect(panel.getByRole("button", { name: "Approve" })).toBeInViewport();
    await expect(panel.locator("[data-criteria]")).toBeInViewport();
  }
});

test("AC-M44-5: under the breakpoint the decision panel stacks below the tabs", async ({ page }) => {
  await page.setViewportSize({ width: 900, height: 900 });
  await page.goto(ITEM);
  await expect(page.locator(`${report} [data-read-full]`)).toBeVisible();
  const review = await page.locator("[data-action-required] [data-review]").boundingBox();
  const side = await page.locator("[data-decision-panel]").boundingBox();
  expect(side!.y).toBeGreaterThanOrEqual(review!.y + review!.height - 1);
  expect(await scrollTraps(page, "[data-action-required]")).toEqual([]);
});

test("AC-M44-6: artifact prose is calm and capped at a readable measure; the page uses the width", async ({ page }) => {
  await page.setViewportSize({ width: 1600, height: 900 });
  for (const scheme of ["dark", "light"] as const) {
    await page.context().addCookies([{ name: "sf-color-scheme", value: scheme, url: "http://127.0.0.1:3100" }]);
    await page.goto(ITEM);
    await expect(page.locator("html")).toHaveAttribute("data-mantine-color-scheme", scheme);
    const m = await page.locator(`${report} .sf-markdown`).evaluate((md) => {
      const probe = document.createElement("span");
      probe.style.cssText = "display:inline-block;width:80ch";
      const p = md.querySelector("p")!;
      p.appendChild(probe);
      const ch80 = probe.getBoundingClientRect().width;
      probe.remove();
      const h1 = getComputedStyle(md.querySelector("h1")!);
      const h2 = getComputedStyle(md.querySelector("h2")!);
      return {
        pWidth: p.getBoundingClientRect().width,
        ch80,
        h1Size: parseFloat(h1.fontSize),
        h2Size: parseFloat(h2.fontSize),
        h1Color: h1.color,
        text: getComputedStyle(document.body).color,
        lineHeight: parseFloat(getComputedStyle(p).lineHeight) / parseFloat(getComputedStyle(p).fontSize),
      };
    });
    expect(m.pWidth).toBeLessThanOrEqual(m.ch80);
    expect(m.h1Size).toBeLessThanOrEqual(20.5);
    expect(m.h2Size).toBeLessThanOrEqual(m.h1Size);
    expect(m.h1Color).toBe(m.text);
    expect(m.lineHeight).toBeGreaterThanOrEqual(1.5);
  }
  const main = await page.locator("[data-action-required]").boundingBox();
  expect(main!.width).toBeGreaterThan(1200);
});

test("AC-M44-7: feedback selection works on the expanded part of an artifact", async ({ page }) => {
  await page.setViewportSize({ width: 1600, height: 900 });
  await page.goto(ITEM);
  await page.locator(`${report} [data-read-full]`).click();
  const target = page.locator(report).getByText("Paragraph 12:", { exact: false });
  await target.scrollIntoViewIfNeeded();
  await target.evaluate((el) => {
    const node = el.firstChild as Text;
    const range = document.createRange();
    range.setStart(node, 0);
    range.setEnd(node, 24);
    window.getSelection()?.removeAllRanges();
    window.getSelection()?.addRange(range);
    el.closest("[data-annotatable]")?.dispatchEvent(new MouseEvent("mouseup", { bubbles: true }));
  });
  await expect(page.locator("[data-selection-popover]")).toBeVisible();
});

test("AC-M44-8: a Mermaid diagram in Markdown is not inside a <pre> and no node label is clipped", async ({ page }) => {
  await page.setViewportSize({ width: 1600, height: 900 });
  await page.goto("/items/m44-diagram");
  await page.locator("[data-review-tab='research-notes']").click();
  const md = page.locator('[data-action-required] [data-review-artifact="research-notes"] .sf-markdown');
  await expect(md.locator(".sf-mermaid svg")).toBeVisible();
  await expect(md.locator(".sf-mermaid svg")).toContainText("approvedFrom(ctx)?");
  expect(await md.locator("pre .sf-mermaid, pre svg").count()).toBe(0);
  const labels = await md.locator(".sf-mermaid svg").evaluate((svg) =>
    [...svg.querySelectorAll("foreignObject")].map((fo) => {
      const box = fo.getBoundingClientRect();
      const inner = (fo.firstElementChild as HTMLElement | null) ?? fo;
      const text = inner.querySelector("p, span, div") as HTMLElement | null;
      return { text: inner.textContent, box: box.width, content: (text ?? inner).scrollWidth, wide: (text ?? inner).getBoundingClientRect().width };
    }).filter((l) => l.text),
  );
  expect(labels.length).toBeGreaterThanOrEqual(4);
  for (const l of labels) {
    expect(l.content, `label "${l.text}" fits its box`).toBeLessThanOrEqual(Math.ceil(l.box) + 1);
    expect(l.wide, `label "${l.text}" fits its box`).toBeLessThanOrEqual(Math.ceil(l.box) + 1);
  }
});
