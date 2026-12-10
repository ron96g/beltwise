// Visual iteration helper (not part of the suite): screenshots /login at given times.
import { chromium } from "@playwright/test";

const times = (process.argv[2] ?? "1000,4500,7000,11000,16000").split(",").map(Number);
const reduced = process.argv[3] === "reduce";
const browser = await chromium.launch({
  executablePath: "/home/ron/.cache/ms-playwright/chromium-1243/chrome-linux64/chrome",
  args: ["--no-sandbox"],
});
const page = await browser.newPage({ viewport: { width: 1280, height: 720 } });
if (reduced) await page.emulateMedia({ reducedMotion: "reduce" });
page.on("console", (m) => m.type() === "error" && console.log("console error:", m.text()));
page.on("pageerror", (e) => console.log("page error:", String(e)));
await page.goto("http://127.0.0.1:3200/login");
// Start timing once the scene renders (textures + compile done): phase attribute present and canvas drawn.
await page.waitForTimeout(500);
const t0 = Date.now();
for (const at of times) {
  await page.waitForTimeout(Math.max(0, at - (Date.now() - t0)));
  const phase = await page.getAttribute("[data-testid=login-scene]", "data-phase");
  await page.screenshot({ path: `/tmp/opencode/p-${at}.png` });
  console.log(at, phase);
}
await browser.close();
