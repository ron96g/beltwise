// The console's cookie-backed colour-scheme manager (ADR-0108 §3), ported from v1's `web/src/ui/color-scheme.ts`. The
// scheme lives in a cookie so `layout.tsx` can read it on the server and render the right scheme on
// `<html data-mantine-color-scheme>` — no flash and no inline script.

import type { MantineColorScheme, MantineColorSchemeManager } from "@mantine/core";

export const COLOR_SCHEME_COOKIE = "sf-color-scheme";

export const isColorScheme = (v: unknown): v is MantineColorScheme => v === "light" || v === "dark" || v === "auto";

/**
 * resolveScheme is the scheme the server renders on `<html>` from the stored cookie value. `auto` cannot be resolved
 * without a browser, so it (and anything invalid) falls back to dark — the console's default since ADR-0130 §4.
 */
export function resolveScheme(stored: unknown): "light" | "dark" {
  return isColorScheme(stored) && stored !== "auto" ? stored : "dark";
}

/** nextScheme is the scheme the light/dark toggle switches to. */
export function nextScheme(scheme: "light" | "dark"): "light" | "dark" {
  return scheme === "light" ? "dark" : "light";
}

/**
 * cookieColorSchemeManager persists the scheme in a cookie so the server renders the right one on `<html>` (no flash,
 * no inline script). Outside a browser it reports the default value.
 */
export function cookieColorSchemeManager(): MantineColorSchemeManager {
  return {
    get(defaultValue) {
      if (typeof document === "undefined") return defaultValue;
      const m = new RegExp(`(?:^|; )${COLOR_SCHEME_COOKIE}=([^;]*)`).exec(document.cookie);
      return m && isColorScheme(m[1]) ? m[1] : defaultValue;
    },
    set(value) {
      document.cookie = `${COLOR_SCHEME_COOKIE}=${value}; path=/; max-age=31536000; samesite=lax`;
    },
    subscribe() {},
    unsubscribe() {},
    clear() {
      document.cookie = `${COLOR_SCHEME_COOKIE}=; path=/; max-age=0`;
    },
  };
}
