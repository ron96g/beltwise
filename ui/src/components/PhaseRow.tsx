"use client";

import { Box, Group, Paper, Text, UnstyledButton } from "@mantine/core";

import { STAGE_STATUS_COLOR, type PhaseView } from "../lib/phase";
import { PHASE_PANEL_ID } from "./PhaseArtifact";

// PhaseRow is the clickable top row of the item's workflow phases (ADR-0112 §1): each phase shows its status and can be
// selected, including a completed phase while the item is active in another. Reshaped from v1's stage progress row. The
// row is a tablist whose tabs control the phase artifact panel (a11y); each tab is a Mantine surface with a coloured
// status dot, so the row reads at a glance.

const tabId = (name: string) => `phase-tab-${name}`;

export function PhaseRow({
  phases,
  selected,
  onSelect,
}: {
  phases: PhaseView[];
  selected?: string;
  onSelect: (name: string) => void;
}) {
  return (
    <Group gap="xs" wrap="wrap" role="tablist" aria-label="Workflow phases" mb="md">
      {phases.map((phase) => {
        const active = phase.name === selected;
        const color = STAGE_STATUS_COLOR[phase.status];
        return (
          <UnstyledButton
            key={phase.name}
            id={tabId(phase.name)}
            role="tab"
            aria-selected={active}
            aria-controls={PHASE_PANEL_ID}
            aria-label={`${phase.name}: ${phase.status}`}
            onClick={() => onSelect(phase.name)}
          >
            <Paper
              withBorder
              px="sm"
              py={6}
              radius="sm"
              bg={active ? "var(--mantine-primary-color-light)" : undefined}
              style={{
                borderColor: active ? "var(--mantine-primary-color-filled)" : undefined,
                opacity: phase.status === "upcoming" ? 0.7 : 1,
              }}
            >
              <Group gap={6} wrap="nowrap">
                <Box aria-hidden style={{ width: 8, height: 8, borderRadius: 4, background: `var(--mantine-color-${color}-6)` }} />
                <Text size="sm" fw={active ? 600 : 500}>
                  {phase.name}
                </Text>
                <Text size="xs" c="dimmed">
                  {phase.status}
                </Text>
              </Group>
            </Paper>
          </UnstyledButton>
        );
      })}
    </Group>
  );
}
