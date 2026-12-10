"use client";

// What a Unit attempt (or a stage) changed, without code (ADR-0153): "3 files · +24 −8", the paths on hover/disclosure.
// The code itself is reviewed in the pull request, never in the console.

import { Text, Tooltip } from "@mantine/core";

import type { ChangeSummary as Change } from "../lib/api";

/** changeLabel is the compact form, e.g. "3 files · +24 −8". */
export function changeLabel(c: Change): string {
  return `${c.files} file${c.files === 1 ? "" : "s"} · +${c.added} −${c.deleted}`;
}

/** sumChanges aggregates changes (a stage's Units). */
export function sumChanges(changes: (Change | undefined)[]): Change | undefined {
  const present = changes.filter((c): c is Change => !!c);
  if (present.length === 0) return undefined;
  const paths = [...new Set(present.flatMap((c) => c.paths ?? []))];
  return {
    files: paths.length || present.reduce((n, c) => n + c.files, 0),
    added: present.reduce((n, c) => n + c.added, 0),
    deleted: present.reduce((n, c) => n + c.deleted, 0),
    paths,
  };
}

export function ChangeBadge({ change }: { change?: Change }) {
  if (!change) return null;
  const paths = change.paths ?? [];
  return (
    <Tooltip label={paths.length ? paths.join("\n") : "no paths"} multiline style={{ whiteSpace: "pre" }} withArrow>
      <Text size="xs" c="dimmed" ff="monospace" data-change-summary data-change-paths={paths.join(",")}>
        {changeLabel(change)}
      </Text>
    </Tooltip>
  );
}
