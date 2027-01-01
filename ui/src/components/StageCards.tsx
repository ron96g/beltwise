"use client";

import { Badge, Group, Stack, Text, UnstyledButton } from "@mantine/core";

import type { BranchStateSummary, ItemDetail, RunSummary, StageStateName, StageStateSummary } from "../lib/api";
import { openDecisionClarification } from "../lib/decisions-state";
import { stageDefaultOpen } from "../lib/fold";
import type { PhaseView } from "../lib/phase";
import { phaseTone } from "../lib/view";
import { Badge as ToneBadge } from "./Badge";
import { ChangeBadge, sumChanges } from "./ChangeSummary";
import { FailureAlert } from "./FailureAlerts";
import { FoldCard } from "./FoldCard";
import { RestartFromHere } from "./RestartButton";
import { RetryButton } from "./RetryButton";
import { StageArtifacts, StageSummary } from "./StageArtifacts";

/** The Mantine colour of each stage state (ADR-0133 §3). */
export const STAGE_STATE_COLOR: Record<StageStateName, string> = {
  pending: "gray",
  active: "cyan",
  "waiting-at-gate": "yellow",
  done: "lime",
  failed: "red",
  superseded: "grape",
};

/** decisionsOpen: the stage has an open decisions Clarification, so its card opens on the Decisions tab (ADR-0139 §4). */
function decisionsOpen(detail: ItemDetail, stage: string): boolean {
  return openDecisionClarification(detail, stage) !== undefined;
}

/**
 * phaseStages returns the selected phase's stages with their state, in workflow order (pending when the API has no
 * state for a stage). An API without the stage projection renders no stage cards.
 */
export function phaseStages(detail: ItemDetail, phase: PhaseView | undefined): StageStateSummary[] {
  if (!phase || !detail.stages) return [];
  return phase.stages.map(
    (name) =>
      detail.stages?.find((s) => s.name === name) ?? { name, phase: phase.name, state: "pending" as const, steps: [] },
  );
}

/**
 * StageCards renders each stage of the selected phase as a foldable card (ADR-0133 §3): its state, its gate and its
 * steps with each step's run status and outcome. Clicking the stage opens the stage drawer; clicking a step opens the
 * run inspector. Completed stages are folded by default and the active one is expanded; the choice persists per item.
 */
export function StageCards({
  detail,
  phase,
  onOpenStage,
  onOpenRun,
}: {
  detail: ItemDetail;
  phase: PhaseView | undefined;
  onOpenStage: (stage: string) => void;
  onOpenRun: (run: string) => void;
}) {
  const stages = phaseStages(detail, phase);
  if (stages.length === 0) return null;
  return (
    <Stack gap="sm" mb="md" aria-label={`Stages of ${phase?.name}`} data-stage-cards>
      {stages.map((stage) => (
        <FoldCard
          key={stage.name}
          item={detail.item.name}
          card={`stage-${stage.name}`}
          label={`stage ${stage.name}`}
          defaultOpen={stageDefaultOpen(stage.state) || decisionsOpen(detail, stage.name)}
          summary={<StageSummary stage={stage.name} detail={detail} />}
          header={
            <UnstyledButton onClick={() => onOpenStage(stage.name)} aria-label={`Open stage ${stage.name}`}>
              <Text fw={600} size="sm" td={stage.state === "superseded" ? "line-through" : undefined}>
                {stage.name}
              </Text>
            </UnstyledButton>
          }
          right={
            <Group gap={6} wrap="nowrap">
              <ChangeBadge change={stageChange(detail, stage.name)} />
              {stage.loop && stage.loop.used > 0 ? (
                <Badge variant="outline" color="orange" size="sm" data-loop={stage.name} title={`loop on ${stage.loop.signal}`}>
                  {`loop ${stage.loop.used}/${stage.loop.maxAttempts}`}
                </Badge>
              ) : null}
              {stage.intentChanged ? (
                <Badge variant="outline" color="yellow" size="sm" data-intent-changed={stage.name}>
                  intent changed since this ran
                </Badge>
              ) : null}
              {stage.gateType ? (
                <Badge variant="outline" color="gray" size="sm" data-gate>
                  {stage.gateType}
                  {stage.gateState ? `: ${stage.gateState}` : ""}
                </Badge>
              ) : null}
              <Badge variant="light" color={STAGE_STATE_COLOR[stage.state]} size="sm" data-stage-state>
                {stage.state}
              </Badge>
            </Group>
          }
        >
          {(detail.failures ?? [])
            .filter((f) => f.stage === stage.name)
            .map((f) => (
              <div key={f.name} style={{ marginBottom: "var(--mantine-spacing-xs)" }}>
                <FailureAlert failure={f} />
              </div>
            ))}
          <StageArtifacts stage={stage.name} detail={detail} />
          {stage.steps.length === 0 ? (
            <Text size="sm" c="dimmed" fs="italic">
              No steps run yet.
            </Text>
          ) : (
            <Stack component="ol" gap={6} style={{ listStyle: "none", padding: 0, margin: 0 }}>
              {stage.steps.map((step) => (
                <Group component="li" key={step.name} gap="sm" wrap="wrap" data-step={step.name}>
                  {step.run ? (
                    <UnstyledButton
                      onClick={() => onOpenRun(step.run!)}
                      aria-label={`Inspect step ${step.name}`}
                      c="var(--mantine-color-anchor)"
                    >
                      <Text size="sm" fw={500}>
                        {step.name}
                      </Text>
                    </UnstyledButton>
                  ) : (
                    <Text size="sm" fw={500} c="dimmed">
                      {step.name}
                    </Text>
                  )}
                  {step.agent ? (
                    <Text size="xs" c="dimmed" ff="monospace">
                      {step.agent}
                    </Text>
                  ) : null}
                  <ToneBadge label={step.phase || "not started"} tone={phaseTone(step.phase ?? "")} />
                  {step.outcome ? (
                    <Text size="xs" c="dimmed">
                      outcome {step.outcome}
                    </Text>
                  ) : null}
                  {stage.name === detail.item.stage && (step.phase === "Failed" || (detail.item.phase === "Blocked" && Boolean(step.run))) ? (
                    <RetryButton item={detail.item.name} step={step.name} />
                  ) : null}
                  {(step.run || step.branches?.some((b) => b.run || b.runs?.length)) && stage.state !== "superseded" ? (
                    <RestartFromHere item={detail.item.name} stage={stage.name} step={step.name} />
                  ) : null}
                  {step.branches?.length ? <BranchGroup branches={step.branches} onOpenRun={onOpenRun} /> : null}
                </Group>
              ))}
            </Stack>
          )}
        </FoldCard>
      ))}
    </Stack>
  );
}

/** stageChange aggregates what a stage's live Unit attempts changed (the newest attempt per Unit; ADR-0153). */
function stageChange(detail: ItemDetail, stage: string) {
  const newest = new Map<string, RunSummary>();
  for (const r of detail.runs) {
    if (r.stage !== stage || r.superseded || !r.change) continue;
    const key = r.unit || r.step || r.name;
    const prev = newest.get(key);
    if (!prev || (r.createdAt ?? "") > (prev.createdAt ?? "")) newest.set(key, r);
  }
  return sumChanges([...newest.values()].map((r) => r.change));
}

/** BranchGroup shows a fan-out step's parallel branches (ADR-0170 §6): each one's state, agent, finding count and
 *  failure reason, opening its run inspector. */
function BranchGroup({ branches, onOpenRun }: { branches: BranchStateSummary[]; onOpenRun: (run: string) => void }) {
  return (
    <Stack gap={4} w="100%" pl="md" data-fan-out-branches>
      {branches.map((b) => (
        <Group key={b.name} gap="xs" wrap="wrap" data-branch={b.name}>
          {b.run ? (
            <UnstyledButton onClick={() => onOpenRun(b.run!)} aria-label={`Inspect branch ${b.name}`} c="var(--mantine-color-anchor)">
              <Text size="sm">{b.name}</Text>
            </UnstyledButton>
          ) : (
            <Text size="sm" c="dimmed">
              {b.name}
            </Text>
          )}
          {b.agent ? (
            <Text size="xs" c="dimmed" ff="monospace">
              {b.agent}
            </Text>
          ) : null}
          {b.runs?.length ? null : <ToneBadge label={b.phase || "queued"} tone={phaseTone(b.phase ?? "")} />}
          {b.findings !== undefined ? (
            <Text size="xs" c="dimmed" data-branch-findings>
              {b.findings} finding{b.findings === 1 ? "" : "s"}
            </Text>
          ) : null}
          {b.message ? (
            <Text size="xs" c="red" data-branch-failure>
              {b.message}
            </Text>
          ) : null}
          {b.runs?.length ? (
            <Stack gap={2} w="100%" pl="md" data-branch-families>
              {b.runs.map((r) => (
                <Group key={r.family} gap="xs" wrap="wrap" data-branch-family={r.family}>
                  <UnstyledButton onClick={() => onOpenRun(r.run)} aria-label={`Inspect branch ${b.name} on ${r.family}`} c="var(--mantine-color-anchor)">
                    <Text size="xs" ff="monospace">
                      {r.family}
                    </Text>
                  </UnstyledButton>
                  <ToneBadge label={r.phase || "queued"} tone={phaseTone(r.phase ?? "")} />
                  {r.findings !== undefined ? (
                    <Text size="xs" c="dimmed">
                      {r.findings} finding{r.findings === 1 ? "" : "s"}
                    </Text>
                  ) : null}
                  {r.message ? (
                    <Text size="xs" c="red">
                      {r.message}
                    </Text>
                  ) : null}
                </Group>
              ))}
            </Stack>
          ) : null}
        </Group>
      ))}
    </Stack>
  );
}
