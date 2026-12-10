"use client";

import { Badge, Card, Group, Stack, Text, ThemeIcon, Title } from "@mantine/core";
import { IconTrophy } from "@tabler/icons-react";

import type { ItemDetail } from "../lib/api";
import { actionArtifactNames } from "../lib/action";
import { downgradeLabel, downgradeOf, itemResult } from "../lib/result";
import { ArtifactBody } from "./ItemPanels";

/**
 * ResultSection keeps what the item produced visible once a human approved its review gate (ADR-0165 §1): the artifacts
 * the gate covered, rendered with the artifact renderer registry (selectable for feedback and questions), unfolded, and
 * how each publication was posted.
 */
export function ResultSection({ detail, onOpenRun }: { detail: ItemDetail; onOpenRun: (run: string) => void }) {
  const result = itemResult(detail);
  if (!result) return null;
  // Action required already renders these in full; here they are a reference (ADR-0190 §4).
  const shown = actionArtifactNames(detail);
  const publications = detail.outbox.filter((m) => !m.superseded && (m.phase === "Delivered" || m.phase === "Failed"));
  return (
    <Card withBorder radius="md" mb="md" data-result data-result-gate={result.gate.stage}>
      <Group gap="xs" mb="sm" justify="space-between" wrap="wrap">
        <Group gap="xs">
          <ThemeIcon color="lime" variant="light" size="md" radius="sm">
            <IconTrophy size={16} />
          </ThemeIcon>
          <Title order={4}>Result</Title>
          <Text size="sm" c="dimmed">
            approved at “{result.gate.stage}”
          </Text>
        </Group>
        <Group gap={6} data-publications>
          {publications.map((m) => {
            const downgrade = downgradeOf(m);
            return (
              <Badge
                key={m.name}
                variant="light"
                color={m.phase === "Failed" ? "red" : downgrade ? "yellow" : "lime"}
                data-publication={m.name}
                title={m.action}
              >
                {m.phase === "Failed" ? `${m.action} failed` : downgrade ? downgradeLabel(downgrade) : `${m.action} delivered`}
              </Badge>
            );
          })}
        </Group>
      </Group>
      <Stack gap="md">
        {result.artifacts.map((a) => (
          <Card key={a.name} withBorder padding="sm" data-result-artifact={a.type}>
            <Group justify="space-between" mb={6}>
              <Text size="sm" fw={600} ff="monospace">
                {a.type}
              </Text>
              {a.producedBy ? (
                <Text size="xs" c="var(--mantine-color-anchor)" style={{ cursor: "pointer" }} onClick={() => onOpenRun(a.producedBy!.name)}>
                  produced by {a.producedBy.name}
                </Text>
              ) : null}
            </Group>
            {shown.has(a.name) ? (
              <Text size="sm" c="dimmed" data-result-reference={a.name}>
                Shown above in Action required.
              </Text>
            ) : (
              <ArtifactBody artifact={a} />
            )}
          </Card>
        ))}
      </Stack>
    </Card>
  );
}
