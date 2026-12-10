import "@mantine/core/styles.css";
import "@mantine/notifications/styles.css";
import "@mantine/charts/styles.css";
import "./globals.css";
import type { ReactNode } from "react";
import { cookies } from "next/headers";

import { Providers } from "../components/Providers";
import { COLOR_SCHEME_COOKIE, resolveScheme } from "../lib/color-scheme";

// The console is read-only (ADR-0105): it renders the control-plane UI API and has no write, approve or decide UI. It
// is styled with Mantine (ADR-0108) and frames every page in the app shell.
export const metadata = {
  title: "Software Factory",
  description: "Read-only view of the factory's work items, their evidence and their transcripts.",
};

export default async function RootLayout({ children }: { children: ReactNode }) {
  const stored = (await cookies()).get(COLOR_SCHEME_COOKIE)?.value;
  // The scheme is read from the cookie on the server and rendered on <html>, so the first paint is already correct
  // (no flash, no inline script; ADR-0108 §3).
  const scheme = resolveScheme(stored);
  return (
    <html lang="en" data-mantine-color-scheme={scheme} suppressHydrationWarning>
      <body>
        <Providers colorScheme={scheme}>{children}</Providers>
      </body>
    </html>
  );
}
