// Shared test support for the console's acceptance tests (ADR-0108 §1). Mantine components require a
// `MantineProvider` at render time, so every presentational component is rendered inside one here — exactly as the app
// wraps it. Tests stay hermetic: no browser, no running control plane, no model.

import { MantineProvider } from "@mantine/core";
import { createElement, type ReactElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";

/** renderInProvider renders an element inside the console's `MantineProvider` (default colour scheme light). */
export function renderInProvider(element: ReactElement): string {
  return renderToStaticMarkup(
    createElement(MantineProvider, { defaultColorScheme: "light" }, element),
  );
}
