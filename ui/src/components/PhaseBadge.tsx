import { Badge as MantineBadge } from "@mantine/core";

// PhaseBadge renders any lifecycle phase (item, run, check, workspace, approval, outbox) as a coloured Mantine badge.
// Extracted and reshaped from v1's `web/src/ui/badges.tsx` `PhaseBadge` (ADR-0112 §1). It is presentational — props in.

const PHASE_COLORS: Record<string, string> = {
  New: "gray",
  Running: "cyan",
  Waiting: "violet",
  Blocked: "red",
  AwaitingApproval: "yellow",
  Done: "lime",
  Closed: "gray",
  Failed: "red",
  Pending: "gray",
  Preparing: "cyan",
  Ready: "lime",
  Succeeded: "lime",
  Proposed: "yellow",
  Approved: "lime",
  Delivering: "cyan",
  Rejected: "red",
  Retired: "gray",
};

const LABELS: Record<string, string> = { AwaitingApproval: "Awaiting approval" };

export function PhaseBadge({
  phase,
  size = "sm",
}: {
  phase?: string;
  size?: "xs" | "sm" | "md" | "lg";
}) {
  const p = phase ?? "New";
  return (
    <MantineBadge color={PHASE_COLORS[p] ?? "gray"} variant="light" size={size}>
      {LABELS[p] ?? p}
    </MantineBadge>
  );
}
