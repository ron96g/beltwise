import { Badge as MantineBadge } from "@mantine/core";

import type { Tone } from "../lib/view";

const TONE_COLOR: Record<Tone, string> = {
  neutral: "gray",
  info: "cyan",
  success: "lime",
  warning: "yellow",
  danger: "red",
};

/**
 * Badge renders a lifecycle phase (item, run, check, workspace, approval, clarification, outbox) as a Mantine badge.
 * It is presentational — props in — so it renders in tests inside a `MantineProvider` (ADR-0108 §1).
 */
export function Badge({ label, tone }: { label: string; tone: Tone }) {
  return (
    <MantineBadge variant="light" color={TONE_COLOR[tone]} styles={UNTRUNCATED}>
      {label}
    </MantineBadge>
  );
}

/** A chip is never cut to "pa…" (ADR-0190 §3): the label keeps its full text. */
const UNTRUNCATED = { root: { maxWidth: "none", overflow: "visible", flexShrink: 0 }, label: { overflow: "visible", textOverflow: "clip" } };
