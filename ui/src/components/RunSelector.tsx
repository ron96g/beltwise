import { Group, Text } from "@mantine/core";

import type { RunSummary } from "../lib/api";
import { phaseTone } from "../lib/view";
import { AnchorLink } from "./AppLink";
import { Badge } from "./Badge";

/**
 * RunSelector lists an item's runs and links each to its transcript (`?run=`); the selected run is marked (ADR-0106
 * §1). It is presentational — props in — so it renders in tests inside a `MantineProvider`.
 */
export function RunSelector({ runs, selected, itemName }: { runs: RunSummary[]; selected?: string; itemName: string }) {
  if (runs.length === 0) {
    return (
      <Text size="sm" c="dimmed" fs="italic">
        No runs to select.
      </Text>
    );
  }
  return (
    <Group component="nav" aria-label="Runs" gap="xs" wrap="wrap">
      {runs.map((run) => {
        const active = run.name === selected;
        return (
          <AnchorLink
            key={run.name}
            href={`/items/${encodeURIComponent(itemName)}?run=${encodeURIComponent(run.name)}`}
            aria-current={active ? "true" : undefined}
            underline="never"
            px="sm"
            py={6}
            style={{
              border: "1px solid var(--mantine-color-default-border)",
              borderRadius: "var(--mantine-radius-sm)",
              background: active ? "var(--mantine-color-cyan-light)" : undefined,
            }}
          >
            <Group gap={6} wrap="nowrap">
              <Text size="sm" fw={500} c={active ? undefined : "dimmed"}>
                {run.name}
              </Text>
              <Badge label={run.phase} tone={phaseTone(run.phase)} />
            </Group>
          </AnchorLink>
        );
      })}
    </Group>
  );
}
