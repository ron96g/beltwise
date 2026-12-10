"use client";

// The client providers for the console (ADR-0108 §1/§3): a Mantine `MantineProvider` with the app theme and the
// cookie-backed colour-scheme manager, the notifications host, and the app shell wrapping every page except the bare
// routes (the login page, ADR-0172 §1). The server reads
// the scheme from the cookie and passes it here so the first paint matches `<html data-mantine-color-scheme>`.

import { MantineProvider, type MantineColorScheme } from "@mantine/core";
import { Notifications } from "@mantine/notifications";
import { usePathname } from "next/navigation";
import { useState, type ReactNode } from "react";

import { isBareRoute } from "../lib/bare-routes";
import { cookieColorSchemeManager } from "../lib/color-scheme";
import { theme } from "../lib/theme";
import { AssistantWidget } from "./AssistantWidget";
import { PrimaryShortcut } from "./PrimaryHint";
import { ConnectedAppShell } from "./AppShell";

export function Providers({ colorScheme, children }: { colorScheme: MantineColorScheme; children: ReactNode }) {
  const [manager] = useState(cookieColorSchemeManager);
  const bare = isBareRoute(usePathname());
  return (
    <MantineProvider theme={theme} defaultColorScheme={colorScheme} colorSchemeManager={manager}>
      <Notifications position="bottom-right" limit={3} />
      <PrimaryShortcut />
      {bare ? children : <ConnectedAppShell assistant={<AssistantWidget />}>{children}</ConnectedAppShell>}
    </MantineProvider>
  );
}
