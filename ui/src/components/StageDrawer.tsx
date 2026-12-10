"use client";

// StageDrawer shows one workflow stage's detail (M20, like v1's `stage-drawer.tsx`): the stage's runs (its steps), its
// inputs and outputs, its gate and its check evidence. It is opened from a stage row in the item view. Read-only.

import { Badge, Drawer, Group, Stack, Table, Text, Title } from "@mantine/core";

import type { CheckRunSummary, ItemDetail, RunSummary } from "../lib/api";
import { deriveStageState } from "../lib/stage-state";
import { phaseTone } from "../lib/view";
import { Badge as ToneBadge } from "./Badge";

/** StageDrawer renders the stage's runs, inputs/outputs, gate and check evidence in a right-hand drawer. */
export function StageDrawer({
  detail,
  stage,
  onClose,
  onOpenRun,
}: {
  detail: ItemDetail;
  stage: string | null;
  onClose: () => void;
  onOpenRun: (run: string) => void;
}) {
  const state = stage ? deriveStageState(detail, stage) : undefined;
  const runs = stage ? (detail.runs ?? []).filter((r) => r.stage === stage) : [];
  const checks = stage ? (detail.checks ?? []).filter((c) => c.stage === stage) : [];
  const gate = stage ? (detail.workflow?.gates ?? []).find((g) => g.stage === stage) : undefined;
  const inputs = unique(runs.flatMap((r) => r.inputs ?? []));
  const outputs = unique(runs.flatMap((r) => r.outputs ?? []));

  return (
    <Drawer opened={!!stage} onClose={onClose} position="right" size="lg" title={stage ? `Stage ${stage}` : undefined}>
      {state ? (
        <Stack gap="md" data-stage-drawer={stage}>
          <Group gap="xs">
            <ToneBadge label={state.status} tone={state.status === "active" ? "info" : state.status === "done" ? "success" : "neutral"} />
            {state.round !== undefined ? (
              <Badge variant="outline" color="gray">
                round {state.round}
              </Badge>
            ) : null}
            {gate ? (
              <Badge variant="outline" color="cyan">
                gate: {gate.type}
              </Badge>
            ) : null}
          </Group>

          <Text size="sm" c="dimmed">
            {state.waitingFor}
          </Text>

          <section>
            <Title order={5} mb={4}>
              Runs
            </Title>
            {runs.length === 0 ? (
              <Text size="sm" c="dimmed" fs="italic">
                No runs in this stage yet.
              </Text>
            ) : (
              <Table verticalSpacing={4} fz="sm">
                <Table.Tbody>
                  {runs.map((run) => (
                    <Table.Tr key={run.name}>
                      <Table.Td>
                        <Text size="sm">{run.step}</Text>
                        <Text size="xs" c="dimmed">
                          {run.agentRef?.name ?? "agent"}
                        </Text>
                        <Text size="xs" c="dimmed" ff="monospace">
                          {run.name}
                        </Text>
                      </Table.Td>
                      <Table.Td>
                        <ToneBadge label={run.phase} tone={phaseTone(run.phase)} />
                      </Table.Td>
                      <Table.Td>
                        <Text
                          component="button"
                          type="button"
                          size="xs"
                          c="cyan"
                          style={{ cursor: "pointer", background: "none", border: 0, padding: 0 }}
                          onClick={() => onOpenRun(run.name)}
                        >
                          Inspect run
                        </Text>
                      </Table.Td>
                    </Table.Tr>
                  ))}
                </Table.Tbody>
              </Table>
            )}
          </section>

          <section>
            <Title order={5} mb={4}>
              Inputs &amp; outputs
            </Title>
            <FieldList label="Reads" values={inputs} />
            <FieldList label="Produces" values={outputs} />
          </section>

          {gate ? (
            <section>
              <Title order={5} mb={4}>
                Gate
              </Title>
              <Text size="sm">
                <Text span fw={600}>
                  {gate.type}
                </Text>
                {gate.approvers?.length ? ` · approvers ${gate.approvers.join(", ")}` : ""}
              </Text>
              {(gate.criteria ?? []).length > 0 ? (
                <Stack component="ul" gap={2} mt={4} style={{ paddingLeft: 18, margin: 0 }}>
                  {gate.criteria!.map((c) => (
                    <li key={c}>
                      <Text size="xs">{c}</Text>
                    </li>
                  ))}
                </Stack>
              ) : null}
            </section>
          ) : null}

          <section>
            <Title order={5} mb={4}>
              Check evidence
            </Title>
            {checks.length === 0 ? (
              <Text size="sm" c="dimmed" fs="italic">
                No checks for this stage.
              </Text>
            ) : (
              <Stack gap="xs">
                {checks.map((check: CheckRunSummary) => (
                  <Group key={check.name} gap="xs" wrap="nowrap" align="flex-start">
                    {check.result ? <ToneBadge label={check.result} tone={phaseTone(check.result === "pass" ? "Succeeded" : "Failed")} /> : null}
                    <Text size="xs" ff="monospace" style={{ whiteSpace: "pre-wrap" }}>
                      {check.check}: {check.log?.trim() || check.message || check.phase}
                    </Text>
                  </Group>
                ))}
              </Stack>
            )}
          </section>
        </Stack>
      ) : null}
    </Drawer>
  );
}

/** FieldList renders a labelled, comma-separated list, or an em dash when empty. */
function FieldList({ label, values }: { label: string; values: string[] }) {
  return (
    <Group gap="xs" wrap="nowrap" align="baseline">
      <Text size="xs" fw={600} c="dimmed" tt="uppercase" style={{ minWidth: 70 }}>
        {label}
      </Text>
      <Text size="sm">{values.length ? values.join(", ") : "—"}</Text>
    </Group>
  );
}

/** unique returns the distinct values of a list, in first-seen order. */
function unique(values: string[]): string[] {
  return [...new Set(values)];
}

/** runsOfStage is exported so the item view can open a stage's inspector without re-deriving it. */
export function runsOfStage(detail: ItemDetail, stage: string): RunSummary[] {
  return (detail.runs ?? []).filter((r) => r.stage === stage);
}
