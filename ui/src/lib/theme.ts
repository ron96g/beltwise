// The console's Mantine theme (ADR-0108 §1, ADR-0130 §4): a high-contrast neon theme, dark by default. The `dark` tuple
// is a near-black palette with crisp light text; the neon colour tuples (cyan, pink, lime, yellow, red, violet) are
// registered so every component follows. `autoContrast` picks black/white text per shade, so a bright neon fill stays
// legible. It is a plain value (no hooks), so it can be passed to `MantineProvider` and imported anywhere.

import { createTheme, type MantineColorsTuple } from "@mantine/core";

/** Neon cyan — the primary accent (~#00f0ff at shade 5). */
const cyan: MantineColorsTuple = [
  "#d5feff", "#a9fcff", "#7af8ff", "#4bf4ff", "#1df2ff", "#00f0ff", "#00c2d1", "#0093a0", "#006570", "#003a41",
];

/** Neon magenta/pink (~#ff2bd6 at shade 5). */
const pink: MantineColorsTuple = [
  "#ffe3f8", "#ffc2f0", "#ff9ce8", "#ff6fdf", "#ff4bda", "#ff2bd6", "#e000b4", "#b0008d", "#800067", "#520041",
];

/** Neon lime (~#39ff14 at shade 5). */
const lime: MantineColorsTuple = [
  "#e6ffdc", "#ccffb8", "#aaff8c", "#88ff5e", "#5fff3a", "#39ff14", "#2bd60d", "#1fa80a", "#167a07", "#0d4f04",
];

/** Electric yellow (~#f5ff00 at shade 5). */
const yellow: MantineColorsTuple = [
  "#fdffe0", "#fbffb3", "#f9ff80", "#f7ff4d", "#f6ff1f", "#f5ff00", "#d6e000", "#b0b800", "#8a9000", "#616600",
];

/** Hot red (~#ff3b5c at shade 5). */
const red: MantineColorsTuple = [
  "#ffe3e8", "#ffc2cc", "#ff9aab", "#ff6f87", "#ff4f6c", "#ff3b5c", "#e00026", "#b0001e", "#800016", "#52000e",
];

/** Neon violet (~#b026ff at shade 5). */
const violet: MantineColorsTuple = [
  "#f3e0ff", "#e3c2ff", "#cd99ff", "#bd7aff", "#c94dff", "#b026ff", "#8e00e0", "#6d00b0", "#4d0080", "#2e0052",
];

// A near-black dark palette: shade 0 is the crisp text, 6 the card/input surface, 7 the body, 9 the deepest black
// (Mantine maps `--mantine-color-text` to dark-0, `--mantine-color-default` to dark-6 and `--mantine-color-body` to
// dark-7).
const dark: MantineColorsTuple = [
  "#f2f4ff", "#cdd0e6", "#9ea3c7", "#6b6f96", "#3a3d5c", "#26263f", "#14142a", "#0a0a12", "#08080f", "#07070d",
];

export const theme = createTheme({
  primaryColor: "cyan",
  // In dark the primary is the pure neon (shade 5); in light it is a darker cyan (shade 7) that passes contrast on white.
  primaryShade: { light: 7, dark: 5 },
  autoContrast: true,
  colors: { cyan, pink, lime, yellow, red, violet, dark },
  fontFamily: "Inter, -apple-system, 'Segoe UI', system-ui, sans-serif",
  fontFamilyMonospace: "'JetBrains Mono', ui-monospace, SFMono-Regular, monospace",
  headings: { fontFamily: "Inter, -apple-system, 'Segoe UI', system-ui, sans-serif", fontWeight: "700" },
  defaultRadius: "md",
  cursorType: "pointer",
  components: {
    Card: { defaultProps: { withBorder: true, shadow: "none", radius: "md" } },
    Paper: { defaultProps: { withBorder: true, shadow: "none" } },
    Badge: { defaultProps: { radius: "sm", fw: 600, tt: "none" } },
    Button: { defaultProps: { radius: "sm", fw: 600 } },
    Table: { defaultProps: { highlightOnHover: true } },
  },
});
