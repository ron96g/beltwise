import { Badge, Card, Group, Stack, Text, ThemeIcon } from "@mantine/core";
import { IconCheck, IconPointFilled } from "@tabler/icons-react";

import type { StageMark, WorkflowStep } from "../lib/workflow";

const MARK_COLOR: Record<StageMark, string> = { done: "lime", active: "cyan", upcoming: "gray" };

function StepIcon({ mark }: { mark: StageMark }) {
  if (mark === "done") return <IconCheck size={12} />;
  if (mark === "active") return <IconPointFilled size={12} />;
  return null;
}

/**
 * WorkflowSteps renders the item's workflow stages in order as a vertical list, each marked done / active / upcoming,
 * with the item's current phase and stage (ADR-0108 §4). It is presentational — props in — so it renders in tests inside
 * a `MantineProvider`. Each row carries `data-status` so the mark is assertable and styleable.
 */
export function WorkflowSteps({
  steps,
  phase,
  stage,
  onSelectStage,
}: {
  steps: WorkflowStep[];
  phase?: string;
  stage?: string;
  onSelectStage?: (stage: string) => void;
}) {
  return (
    <Card mb="md">
      <Group justify="space-between" mb="sm">
        <Text fw={600} size="sm">
          Workflow steps
        </Text>
        <Group gap="xs">
          {phase ? (
            <Badge variant="light" color="cyan">
              {phase}
            </Badge>
          ) : null}
          {stage ? (
            <Text size="xs" c="dimmed">
              stage <Text span fw={600}>{stage}</Text>
            </Text>
          ) : null}
        </Group>
      </Group>
      <Stack component="ul" role="list" aria-label="Workflow steps" gap="xs" style={{ listStyle: "none", padding: 0, margin: 0 }}>
        {steps.map((step) => (
          <Group
            component="li"
            key={step.name}
            gap="sm"
            wrap="nowrap"
            data-status={step.mark}
            data-stage={step.name}
            aria-label={`${step.name}: ${step.mark}`}
            onClick={onSelectStage ? () => onSelectStage(step.name) : undefined}
            style={onSelectStage ? { cursor: "pointer" } : undefined}
          >
            <ThemeIcon
              size="sm"
              radius="xl"
              variant={step.mark === "upcoming" ? "light" : "filled"}
              color={MARK_COLOR[step.mark]}
            >
              <StepIcon mark={step.mark} />
            </ThemeIcon>
            <Text size="sm" fw={step.mark === "active" ? 600 : 400}>
              {step.name}
            </Text>
            <Text size="xs" c="dimmed">
              {step.mark}
            </Text>
          </Group>
        ))}
      </Stack>
    </Card>
  );
}
