// Browser acceptance tests for the in-site assistant (ADR-0109, ADR-0107, ADR-0110, ADR-0111). Each test names the
// criterion it proves: AC-M8-1 (the bottom-right launcher opens a closable, resizable panel), AC-M8-3/AC-M10-3 (the
// page registers its WebMCP tools exactly once), AC-M10-3 (a page read tool reads through the same-origin proxy, never
// the control-plane UI API), AC-M8-2 (the chat streams a reply from the model proxy through the Next route), AC-M11-1
// (the assistant answers a message with a streamed reply), AC-M11-2 (the panel opens larger, resizes in both dimensions
// and its close control stays reachable at maximum size), AC-M11-3 (the thread survives a refresh), AC-M12-1 (the
// assistant stays open across client-side navigation), AC-M12-2 (the open state and size are restored after a reload).

import { expect, test } from "./fixtures";

const CATALOG = ["filter_items", "get_item_evidence", "get_transcript", "list_items", "open_item", "open_run", "open_stage", "scroll_to_action", "select_phase", "select_tab", "show_quote"];

// The origin of the stub UI API the Next app is pointed at (playwright.config.ts). The browser must never reach it.
const UI_API_ORIGIN = "http://127.0.0.1:3199";

/** webmcpNames reads the tool names the page has registered with WebMCP. */
function webmcpNames(page: import("@playwright/test").Page) {
  return page.evaluate(async () => {
    const context = document.modelContext;
    if (!context) {
      return null;
    }
    const tools = await context.getTools();
    return tools.map((tool) => tool.name).sort();
  });
}

// AC-M8-1: the dashboard mounts a floating chat panel, opened from a button in the bottom-right corner, that can be
// closed and resized.
test("AC-M8-1: the launcher opens a closable, resizable floating chat panel anchored bottom-right", async ({ page }) => {
  await page.goto("/");

  // Closed: a floating launcher in the bottom-right corner.
  const launcher = page.getByRole("button", { name: "Open assistant" });
  await expect(launcher).toBeVisible();
  await expect(launcher).toHaveAttribute("aria-expanded", "false");
  const viewport = page.viewportSize()!;
  const launcherBox = (await launcher.boundingBox())!;
  expect(launcherBox.x).toBeGreaterThan(viewport.width / 2);
  expect(launcherBox.y).toBeGreaterThan(viewport.height / 2);

  // Opening it shows the floating panel.
  await launcher.click();
  const panel = page.getByLabel("Assistant chat");
  await expect(panel).toBeVisible();
  await expect(panel.getByText("Rivet", { exact: true })).toBeVisible();
  await expect(page.getByRole("button", { name: "Close assistant" })).toHaveAttribute("aria-expanded", "true");

  // The resize affordance grows the panel when dragged (the panel is anchored bottom-right, so dragging its left handle
  // left grows its width).
  const handle = page.getByRole("separator", { name: "Resize chat panel" });
  await expect(handle).toBeVisible();
  const before = (await panel.boundingBox())!;
  const handleBox = (await handle.boundingBox())!;
  await page.mouse.move(handleBox.x + 8, handleBox.y + 8);
  await page.mouse.down();
  await page.mouse.move(handleBox.x + 8 - 300, handleBox.y + 8, { steps: 5 });
  await page.mouse.up();
  const after = (await panel.boundingBox())!;
  expect(after.width).toBeGreaterThan(before.width + 200);

  // At a large panel size the panel never grows under the app header, so the close control stays clickable.
  const header = (await page.getByRole("banner").boundingBox())!;
  expect(after.y).toBeGreaterThanOrEqual(header.y + header.height);
  await expect(page.getByRole("button", { name: "Close chat" })).toBeEnabled();
  await page.getByRole("button", { name: "Close chat" }).click();
  await expect(page.getByLabel("Assistant chat")).toHaveCount(0);
  await expect(page.getByRole("button", { name: "Open assistant" })).toHaveAttribute("aria-expanded", "false");
});

// AC-M8-3: the dashboard registers WebMCP in-page tools with the official W3C polyfill and exposes the same tools to
// the chat as frontend tools, so the agent can navigate and act on the site.
// AC-M10-3: in the browser, the page registers its WebMCP tools exactly once.
test("AC-M8-3/AC-M10-3: the page registers its WebMCP tools exactly once, including across a remount", async ({
  page,
}) => {
  await page.goto("/");
  await expect(page.getByRole("heading", { name: "Work items" })).toBeVisible();

  // The page registers the catalog with WebMCP once the client mounts.
  await expect.poll(() => webmcpNames(page), { timeout: 10_000 }).toEqual(CATALOG);

  // Navigate the site through the assistant's own tool (a client-side route change), which re-runs the assistant's
  // registration effect in place; the abort cleanup must unregister the previous registration, so the catalog is still
  // registered exactly once (the guard React strict mode relies on).
  await page.evaluate(async () => {
    const context = document.modelContext;
    if (!context) {
      return;
    }
    const tools = await context.getTools();
    const tool = tools.find((candidate) => candidate.name === "open_item");
    if (tool) {
      await context.executeTool(tool, { name: "demo-item" });
    }
  });
  await expect(page).toHaveURL(/\/items\/demo-item$/);
  await expect.poll(() => webmcpNames(page), { timeout: 10_000 }).toEqual(CATALOG);
  expect(new Set((await webmcpNames(page)) ?? []).size).toBe(CATALOG.length);
});

// AC-M10-3: in the browser, the assistant panel opens from the bottom-right button and closes, and the page registers
// its WebMCP tools exactly once. A page read tool reads through the console's same-origin proxy, never the UI API.
test("AC-M10-3: a page read tool reads through the same-origin proxy, never the control-plane UI API", async ({
  page,
}) => {
  const requests: string[] = [];
  page.on("request", (request) => requests.push(request.url()));

  await page.goto("/");
  await expect(page.getByRole("heading", { name: "Work items" })).toBeVisible();
  await expect.poll(() => page.evaluate(() => !!document.modelContext), { timeout: 10_000 }).toBe(true);

  // Invoke a read tool the way an in-page agent would: it must read through the same-origin proxy.
  const result = await page.evaluate(async () => {
    const context = document.modelContext;
    if (!context) {
      return null;
    }
    const tools = await context.getTools();
    const tool = tools.find((candidate) => candidate.name === "list_items");
    if (!tool) {
      return null;
    }
    return context.executeTool(tool, {});
  });
  expect(result).not.toBeNull();
  expect(result).toContain("demo-item");

  // A same-origin `/api/ui/...` request was made, and nothing reached the control-plane UI API origin.
  expect(requests.some((url) => new URL(url).pathname.startsWith("/api/ui/"))).toBe(true);
  expect(requests.filter((url) => url.startsWith(UI_API_ORIGIN))).toEqual([]);
});

// AC-M8-2: the chat streams a reply from the factory's model proxy through a Next route; the proxy is the only model
// path and records the usage.
test("AC-M8-2: the chat streams a reply through the Next route from the model proxy", async ({ page }) => {
  await page.goto("/");

  await page.getByRole("button", { name: "Open assistant" }).click();
  await page.getByPlaceholder("Ask Rivet…").fill("hello");
  await page.getByRole("button", { name: "Send" }).click();

  // The reply is the stub proxy's canned assistant message, streamed back through the route.
  await expect(page.getByText("Hello from the stub model.")).toBeVisible({ timeout: 15_000 });
});

// AC-M11-1: the chat streams a reply through the model proxy: a browser test sends a message and the console renders
// an assistant reply (the proxy streams the upstream response).
test("AC-M11-1: the assistant answers a message with a streamed reply", async ({ page }) => {
  await page.goto("/");

  await page.getByRole("button", { name: "Open assistant" }).click();
  const panel = page.getByLabel("Assistant chat");
  await expect(panel).toBeVisible();
  await panel.getByPlaceholder("Ask Rivet…").fill("What can you do?");
  await panel.getByRole("button", { name: "Send" }).click();

  // The assistant reply is streamed from the model proxy (the stub's SSE) through the Next route and rendered.
  await expect(panel.getByText("Hello from the stub model.")).toBeVisible({ timeout: 15_000 });
});

// AC-M11-3: the chat thread survives a page reload: the conversation is restored after a refresh.
test("AC-M11-3: the conversation is restored after a refresh", async ({ page }) => {
  const question = "remember: the eagle lands at dawn";

  await page.goto("/");
  await page.getByRole("button", { name: "Open assistant" }).click();
  await page.getByPlaceholder("Ask Rivet…").fill(question);
  await page.getByRole("button", { name: "Send" }).click();
  await expect(page.getByText("Hello from the stub model.")).toBeVisible({ timeout: 15_000 });

  // The turn is persisted client-side once it finishes, so a reload can restore it.
  await expect
    .poll(() => page.evaluate(() => localStorage.getItem("factory.chat.thread")))
    .toContain(question);

  // Reload: the panel's open state is now persisted (AC-M12-2), so it is restored open; the conversation is restored
  // from storage.
  await page.reload();
  await expect(page.getByLabel("Assistant chat")).toBeVisible();
  await expect(page.getByText(question)).toBeVisible();
  await expect(page.getByText("Hello from the stub model.")).toBeVisible();
});

// AC-M31-13: "New chat" empties the thread, and the empty thread is what a reload restores.
test("AC-M31-13: New chat starts an empty conversation that survives a reload", async ({ page }) => {
  const question = "a question for the old chat";

  await page.goto("/");
  await page.getByRole("button", { name: "Open assistant" }).click();
  await page.getByPlaceholder("Ask Rivet…").fill(question);
  await page.getByRole("button", { name: "Send" }).click();
  await expect(page.getByText("Hello from the stub model.")).toBeVisible({ timeout: 15_000 });

  await page.getByRole("button", { name: "New chat" }).click();
  await expect(page.getByText(question)).toHaveCount(0);
  await expect(page.getByText("Hello from the stub model.")).toHaveCount(0);

  await page.reload();
  await expect(page.getByLabel("Assistant chat")).toBeVisible();
  await expect(page.getByText(question)).toHaveCount(0);
});

// AC-M11-2: the assistant panel is resizable in width and height, opens larger by default, and never overlaps the app
// header (its close control is reachable at maximum size). A taller viewport so the larger default panel is visible.
test.describe("the resizable assistant panel", () => {
  test.use({ viewport: { width: 1280, height: 900 } });

  test("AC-M11-2: the panel opens larger, resizes in both dimensions and its close control stays reachable", async ({
    page,
  }) => {
    await page.goto("/");
    await page.getByRole("button", { name: "Open assistant" }).click();
    const panel = page.getByLabel("Assistant chat");
    await expect(panel).toBeVisible();

    // It opens larger than the previous fixed panel (400x560).
    const opened = (await panel.boundingBox())!;
    expect(opened.width).toBeGreaterThan(420);
    expect(opened.height).toBeGreaterThan(560);

    // The corner handle is keyboard-operable: focusing it and pressing an arrow resizes the panel.
    const handle = page.getByRole("separator", { name: "Resize chat panel" });
    await handle.focus();
    await expect(handle).toBeFocused();
    await page.keyboard.press("ArrowLeft");
    await page.keyboard.press("ArrowUp");
    const afterKeys = (await panel.boundingBox())!;
    expect(afterKeys.width).toBeGreaterThan(opened.width);
    expect(afterKeys.height).toBeGreaterThan(opened.height);

    // The corner handle also resizes both dimensions by pointer: bottom-right anchored, so dragging up-left grows it.
    const handleBox = (await handle.boundingBox())!;
    await page.mouse.move(handleBox.x + 8, handleBox.y + 8);
    await page.mouse.down();
    await page.mouse.move(handleBox.x + 8 - 120, handleBox.y + 8 - 120, { steps: 6 });
    await page.mouse.up();
    const resized = (await panel.boundingBox())!;
    expect(resized.width).toBeGreaterThan(afterKeys.width + 80);
    expect(resized.height).toBeGreaterThan(afterKeys.height + 80);

    // Dragging past the cap cannot push the panel under the app header, and the close control stays clickable.
    const handleBox2 = (await handle.boundingBox())!;
    await page.mouse.move(handleBox2.x + 8, handleBox2.y + 8);
    await page.mouse.down();
    await page.mouse.move(handleBox2.x + 8, handleBox2.y + 8 - 600, { steps: 8 });
    await page.mouse.up();
    const header = (await page.getByRole("banner").boundingBox())!;
    const maxed = (await panel.boundingBox())!;
    expect(maxed.y).toBeGreaterThanOrEqual(header.y + header.height);
    await page.getByRole("button", { name: "Close chat" }).click();
    await expect(page.getByLabel("Assistant chat")).toHaveCount(0);
  });
});

// AC-M12-1: the assistant panel stays open while navigating between console pages: clicking a work item opens its
// detail and the chat remains open (the shell and the assistant are not remounted; ADR-0111 §1).
test("AC-M12-1: the assistant stays open while opening a work item", async ({ page }) => {
  await page.goto("/");
  await page.getByRole("button", { name: "Open assistant" }).click();
  const panel = page.getByLabel("Assistant chat");
  await expect(panel).toBeVisible();

  // Put a turn in the thread, so "stays open" also means "keeps the conversation".
  await panel.getByPlaceholder("Ask Rivet…").fill("keep this thread");
  await panel.getByRole("button", { name: "Send" }).click();
  await expect(panel.getByText("Hello from the stub model.")).toBeVisible({ timeout: 15_000 });

  // Opening a work item is a client-side navigation: the URL changes, the detail renders, and the assistant is still
  // open with its thread intact — no full reload, no remount.
  await page.getByRole("link", { name: "Gated item (waits for approval)" }).click();
  await expect(page).toHaveURL(/\/items\/gated-item$/);
  await expect(page.getByRole("heading", { name: "Gated item (waits for approval)" })).toBeVisible();
  await expect(panel).toBeVisible();
  await expect(page.getByRole("button", { name: "Close assistant" })).toHaveAttribute("aria-expanded", "true");
  await expect(panel.getByText("keep this thread")).toBeVisible();
  await expect(panel.getByText("Hello from the stub model.")).toBeVisible();
});

// AC-M12-2: the assistant's open state and panel size are restored after a hard reload. A taller viewport so the panel
// is not clipped by the height cap and the size round-trips exactly.
test.describe("the persisted assistant panel", () => {
  test.use({ viewport: { width: 1280, height: 900 } });

  test("AC-M12-2: the panel is restored open at the same size after a hard reload", async ({ page }) => {
    await page.goto("/");
    await page.getByRole("button", { name: "Open assistant" }).click();
    const panel = page.getByLabel("Assistant chat");
    await expect(panel).toBeVisible();

    // Resize to a custom size (keyboard, so it is deterministic and not clipped by the cap).
    const handle = page.getByRole("separator", { name: "Resize chat panel" });
    await handle.focus();
    for (let i = 0; i < 6; i += 1) {
      await page.keyboard.press("ArrowLeft");
      await page.keyboard.press("ArrowUp");
    }
    const before = (await panel.boundingBox())!;
    expect(before.width).toBeGreaterThan(480); // grew from the default width
    expect(before.height).toBeGreaterThan(620); // grew from the default height

    // The open state and the size are persisted client-side, so a hard reload restores the panel as it was.
    await page.reload();
    const restored = page.getByLabel("Assistant chat");
    await expect(restored).toBeVisible();
    await expect(page.getByRole("button", { name: "Close assistant" })).toHaveAttribute("aria-expanded", "true");
    const after = (await restored.boundingBox())!;
    expect(Math.abs(after.width - before.width)).toBeLessThanOrEqual(2);
    expect(Math.abs(after.height - before.height)).toBeLessThanOrEqual(2);
  });
});
