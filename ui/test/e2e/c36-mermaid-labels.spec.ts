// Browser acceptance tests for C36 (ADR-0210): a Mermaid diagram rendered in an artifact never clips a label — every
// label's text fits its box, for flowchart, sequence and class diagrams, in both colour schemes.

import type { Page } from "@playwright/test";
import { expect, test } from "./fixtures";

async function setScheme(page: Page, scheme: "dark" | "light"): Promise<void> {
  const html = page.locator("html");
  if ((await html.getAttribute("data-mantine-color-scheme")) === scheme) return;
  await page.getByRole("button", { name: scheme === "dark" ? "Switch to dark" : "Switch to light" }).click();
  await expect(html).toHaveAttribute("data-mantine-color-scheme", scheme);
}

type Label = { diagram: number; text: string; box: { w: number; h: number }; content: { w: number; h: number }; out: boolean };

/** labels measures every text label: HTML labels (foreignObject) and SVG text, against the box that holds them. */
async function labels(page: Page): Promise<Label[]> {
  const md = page.locator('[data-action-required] [data-review-artifact="research-notes"] .sf-markdown');
  await expect(md.locator(".sf-mermaid svg")).toHaveCount(3);
  return md.evaluate((root) => {
    const out: Label[] = [];
    root.querySelectorAll(".sf-mermaid svg").forEach((svg, diagram) => {
      svg.querySelectorAll("foreignObject").forEach((fo) => {
        const text = (fo.textContent ?? "").trim();
        if (!text) return;
        const box = fo.getBoundingClientRect();
        let w = 0;
        let h = 0;
        let outside = false;
        fo.querySelectorAll("*").forEach((el) => {
          const e = el as HTMLElement;
          w = Math.max(w, e.scrollWidth * (box.width / Math.max(1, (fo as SVGForeignObjectElement).width.baseVal.value)));
          const r = e.getBoundingClientRect();
          if (r.width && (r.right > box.right + 1 || r.bottom > box.bottom + 1 || r.left < box.left - 1)) outside = true;
          h = Math.max(h, r.height);
        });
        // Text nodes laid out beyond the box (overflow is visible in foreignObject but clipped by it).
        const range = document.createRange();
        range.selectNodeContents(fo);
        const tr = range.getBoundingClientRect();
        if (tr.right > box.right + 1 || tr.bottom > box.bottom + 1 || tr.left < box.left - 1 || tr.top < box.top - 1) outside = true;
        out.push({ diagram, text, box: { w: box.width, h: box.height }, content: { w, h }, out: outside });
      });
      // Sequence diagrams draw SVG <text>: each actor/note label must lie inside the rect it is drawn in.
      svg.querySelectorAll("g").forEach((g) => {
        const rect = g.querySelector(":scope > rect");
        const t = g.querySelector(":scope > text");
        if (!rect || !t || !(t.textContent ?? "").trim()) return;
        const b = rect.getBoundingClientRect();
        const r = t.getBoundingClientRect();
        const outside = r.left < b.left - 1 || r.right > b.right + 1 || r.top < b.top - 1 || r.bottom > b.bottom + 1;
        out.push({ diagram, text: (t.textContent ?? "").trim(), box: { w: b.width, h: b.height }, content: { w: r.width, h: r.height }, out: outside });
      });
    });
    return out;
  });
}

for (const scheme of ["light", "dark"] as const) {
  test(`AC-C36-1: every Mermaid node label fits its box (${scheme})`, async ({ page }) => {
    await page.setViewportSize({ width: 1600, height: 900 });
    await page.goto("/items/c36-diagram");
    await setScheme(page, scheme);
    await page.locator("[data-review-tab='research-notes']").click();
    const ls = await labels(page);
    expect(ls.filter((l) => l.diagram === 0).length).toBeGreaterThanOrEqual(5);
    expect(ls.filter((l) => l.diagram === 1).length).toBeGreaterThanOrEqual(2);
    for (const l of ls) expect(l.content.w, `label "${l.text}" width fits its box`).toBeLessThanOrEqual(Math.ceil(l.box.w) + 1);
    for (const l of ls) expect(l.out, `label "${l.text}" (diagram ${l.diagram}) fits its box ${JSON.stringify(l)}`).toBe(false);
  });
}

test("AC-C36-2: a Mermaid label ignores the artifact prose styles (font, code, links)", async ({ page }) => {
  await page.setViewportSize({ width: 1600, height: 900 });
  await page.goto("/items/c36-diagram");
  await page.locator("[data-review-tab='research-notes']").click();
  const md = page.locator('[data-action-required] [data-review-artifact="research-notes"] .sf-markdown');
  await expect(md.locator(".sf-mermaid svg")).toHaveCount(3);
  const styles = await md.evaluate((root) => {
    const svg = root.querySelector(".sf-mermaid svg") as SVGElement;
    const code = svg.querySelector("foreignObject code") as HTMLElement | null;
    const p = svg.querySelector("foreignObject p, foreignObject span") as HTMLElement;
    const svgFont = getComputedStyle(svg).fontFamily;
    return { hasCode: !!code, svgFont, labelFont: getComputedStyle(p).fontFamily, codeFont: code ? getComputedStyle(code).fontFamily : svgFont, codeSize: code ? getComputedStyle(code).fontSize : getComputedStyle(p).fontSize, labelSize: getComputedStyle(p).fontSize };
  });
  expect(styles.hasCode).toBe(true);
  expect(styles.labelFont).toBe(styles.svgFont);
  expect(styles.codeFont).toBe(styles.svgFont);
  expect(styles.codeSize).toBe(styles.labelSize);
});
