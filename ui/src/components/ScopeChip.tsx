"use client";

// A scoped check's module scope (ADR-0155): "changed · spectre", "full", "not applicable",
// with the reason on hover.

import { Badge, Tooltip } from "@mantine/core";

import type { CheckRunSummary } from "../lib/api";

// affected only appears on CheckRuns recorded before ADR-0206.
const COLOR: Record<string, string> = { full: "gray", changed: "cyan", affected: "blue", none: "lime" };

export function ScopeChip({ scope }: { scope?: CheckRunSummary["scope"] }) {
  if (!scope) return null;
  const label = scope.mode === "none" ? "not applicable" : scope.modules?.length ? `${scope.mode} · ${scope.modules.join(" ")}` : scope.mode;
  return (
    <Tooltip label={scope.reason} withArrow multiline maw={360}>
      <Badge size="xs" variant="light" color={COLOR[scope.mode] ?? "gray"} data-scope-chip={scope.mode} styles={UNTRUNCATED}>
        {label}
      </Badge>
    </Tooltip>
  );
}

/** A chip is never cut to "pa…" (ADR-0190 §3): the label keeps its full text. */
const UNTRUNCATED = { root: { maxWidth: "none", overflow: "visible", flexShrink: 0 }, label: { overflow: "visible", textOverflow: "clip" } };
