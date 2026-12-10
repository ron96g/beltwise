"use client";

// Internal links navigate with Next's client-side router (ADR-0111 §1), so moving around the console keeps the shell —
// and the assistant mounted in it — alive (no full reload, no remount). `next/link` is a **client** component and a
// React Server Component cannot pass a component reference (`component={Link}`) to a client component, so the
// server-rendered presentational modules (ItemsList, RunSelector, ItemDetail, the item page) render these thin client
// wrappers instead of passing the reference across the boundary. External links stay plain anchors.

import { Anchor, Text, type AnchorProps, type TextProps } from "@mantine/core";
import Link from "next/link";
import type { ReactNode } from "react";

/** AnchorLink is a Mantine `Anchor` that navigates client-side (ADR-0111 §1). */
export function AnchorLink({ href, children, ...props }: AnchorProps & { href: string; children?: ReactNode }) {
  return (
    <Anchor component={Link} href={href} {...props}>
      {children}
    </Anchor>
  );
}

/** TextLink is a Mantine `Text` that renders a client-side link (ADR-0111 §1). */
export function TextLink({ href, children, ...props }: TextProps & { href: string; children?: ReactNode }) {
  return (
    <Text component={Link} href={href} {...props}>
      {children}
    </Text>
  );
}
