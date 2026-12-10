"use client";

// The Plan & Design tab (ADR-0190 §2): the approved plan and design, whatever stage the item is in — the newest live
// artifact of each design type, rendered through the renderer registry and selectable for feedback.

import { Card, Group, Stack, Text } from "@mantine/core";

import type { ItemDetail } from "../lib/api";
import { planDesignArtifacts } from "../lib/plan-design";
import { EmptyState } from "./EmptyState";
import { ArtifactBody } from "./ItemPanels";

export function PlanDesignTab({ detail, onOpenRun }: { detail: ItemDetail; onOpenRun: (run: string) => void }) {
  const artifacts = planDesignArtifacts(detail);
  if (artifacts.length === 0) {
    return (
      <div data-plan-design-empty>
        <EmptyState title="Nothing approved yet" hint="The plan and design appear here once a human approved them." />
      </div>
    );
  }
  return (
    <Stack gap="md" data-plan-design>
      {artifacts.map((a) => (
        <Card key={a.name} withBorder padding="sm" data-plan-design-artifact={a.type}>
          <Group justify="space-between" mb={6}>
            <Text size="sm" fw={600} ff="monospace">
              {a.type}
            </Text>
            <Group gap="xs">
              <Text size="xs" c="dimmed">
                stage {a.stage}
              </Text>
              {a.producedBy ? (
                <Text size="xs" c="var(--mantine-color-anchor)" style={{ cursor: "pointer" }} onClick={() => onOpenRun(a.producedBy!.name)}>
                  produced by {a.producedBy.name}
                </Text>
              ) : null}
            </Group>
          </Group>
          <ArtifactBody artifact={a} />
        </Card>
      ))}
    </Stack>
  );
}
