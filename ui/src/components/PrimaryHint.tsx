"use client";

// The subtle shortcut hint on a primary button, and the props that mark it (see lib/primary-shortcut).

import { Kbd } from "@mantine/core";
import { useEffect, useState } from "react";

import { installPrimaryShortcut, primaryShortcutLabel } from "../lib/primary-shortcut";

export function PrimaryHint() {
  const [label, setLabel] = useState("Ctrl+Enter");
  useEffect(() => setLabel(primaryShortcutLabel()), []);
  return (
    <Kbd size="xs" style={{ opacity: 0.6, fontSize: 9, padding: "0 4px" }} data-primary-hint>
      {label}
    </Kbd>
  );
}

/** primary marks a Mantine Button as its scope's primary action, with the hint. */
export function primary(on = true): { "data-primary-action"?: true; rightSection?: React.ReactNode } {
  return on ? { "data-primary-action": true, rightSection: <PrimaryHint /> } : {};
}

/** PrimaryShortcut installs the one listener for the whole console. */
export function PrimaryShortcut() {
  useEffect(() => installPrimaryShortcut(), []);
  return null;
}
