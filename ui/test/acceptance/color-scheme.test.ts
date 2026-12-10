// Acceptance test for the console's light/dark colour scheme (ADR-0108 §3, ADR-0100).
// Registry: acceptance/criteria.yaml (AC-M9-2).
import assert from "node:assert/strict";
import test from "node:test";
import { createElement as h } from "react";

import { ColorSchemeToggle } from "../../src/components/AppShell.tsx";
import {
  COLOR_SCHEME_COOKIE,
  cookieColorSchemeManager,
  nextScheme,
  resolveScheme,
} from "../../src/lib/color-scheme.ts";
import { renderInProvider } from "./support.ts";

// AC-M9-2: the console offers a light/dark colour-scheme toggle that persists across reloads and is applied on first
// paint.
test("AC-M9-2: the colour-scheme toggle persists in a cookie and is applied on first paint", () => {
  // The scheme the server renders on <html> is resolved from the stored cookie value (first paint, no flash). Since
  // ADR-0130 §4 the default scheme is dark.
  assert.equal(resolveScheme(undefined), "dark"); // the default
  assert.equal(resolveScheme("dark"), "dark");
  assert.equal(resolveScheme("light"), "light");
  assert.equal(resolveScheme("auto"), "dark"); // "auto" cannot be resolved server-side
  assert.equal(resolveScheme("nonsense"), "dark");

  // The toggle flips the scheme.
  assert.equal(nextScheme("light"), "dark");
  assert.equal(nextScheme("dark"), "light");

  // The cookie-backed manager round-trips the scheme (persists across reloads).
  const doc = { cookie: "" };
  const globalWithDocument = globalThis as { document?: unknown };
  const previous = globalWithDocument.document;
  globalWithDocument.document = doc;
  try {
    const manager = cookieColorSchemeManager();
    assert.equal(manager.get("dark"), "dark"); // unset -> the default
    manager.set("light");
    assert.match(doc.cookie, new RegExp(`${COLOR_SCHEME_COOKIE}=light`));
    assert.equal(manager.get("dark"), "light"); // round-trips
    manager.clear();
    assert.equal(manager.get("dark"), "dark"); // cleared -> the default again
  } finally {
    globalWithDocument.document = previous;
  }

  // The toggle reflects the current scheme: in light it offers dark, in dark it offers light.
  const light = renderInProvider(h(ColorSchemeToggle, { scheme: "light", onToggle: () => {} }));
  assert.match(light, /aria-label="Switch to dark"/);
  const dark = renderInProvider(h(ColorSchemeToggle, { scheme: "dark", onToggle: () => {} }));
  assert.match(dark, /aria-label="Switch to light"/);
});
