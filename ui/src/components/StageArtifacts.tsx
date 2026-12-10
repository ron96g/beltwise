"use client";

// A stage card's artifacts (ADR-0139 §3): a one-glance summary of the stage's main artifact (its registered summary,
// else the generic one) and the full artifacts folded behind "Show details" — a registered stage view (the plan's tabs)
// or each artifact rendered. The fold state persists per item and stage.

import { Button, Collapse, Stack, Text } from "@mantine/core";
import { IconChevronDown, IconChevronRight } from "@tabler/icons-react";

import type { ArtifactSummary, ItemDetail } from "../lib/api";
import { actionArtifactNames } from "../lib/action";
import { openDecisionClarification } from "../lib/decisions-state";
import { artifactSummarizer, stageView } from "./artifacts";
import { StructuredArtifact } from "./artifacts/StructuredArtifact";
import { genericSummary, parsedValue } from "./artifacts/summaries";
import { useFold } from "./FoldCard";
import { ArtifactPreview } from "./ArtifactPreview";
import { SelectionLayer } from "./SelectionLayer";

/** mainArtifact is the stage's newest artifact (the stage's latest output). */
function mainArtifact(artifacts: ArtifactSummary[]): ArtifactSummary | undefined {
  return [...artifacts].sort((a, b) => (b.createdAt ?? "").localeCompare(a.createdAt ?? "") || b.name.localeCompare(a.name))[0];
}

/** pickMain is the artifact a stage is summarised by: the one with a registered stage view (the plan), else the newest. */
function pickMain(artifacts: ArtifactSummary[]): ArtifactSummary | undefined {
  return artifacts.find((a) => stageView([a.type])) ?? mainArtifact(artifacts);
}

/** StageSummary is the one-glance summary shown on a stage card even when it is folded. */
export function StageSummary({ stage, detail }: { stage: string; detail: ItemDetail }) {
  const main = pickMain((detail.artifacts ?? []).filter((a) => a.stage === stage));
  if (!main) return null;
  const Summary = artifactSummarizer(main.type) ?? genericSummary;
  return (
    <div data-stage-summary={main.type}>
      <Summary artifact={main} value={parsedValue(main)} detail={detail} />
    </div>
  );
}

export function StageArtifacts({ stage, detail }: { stage: string; detail: ItemDetail }) {
  // An artifact Action required renders in full is not inlined again (ADR-0190 §4).
  const shown = actionArtifactNames(detail);
  const all = (detail.artifacts ?? []).filter((a) => a.stage === stage);
  const artifacts = all.filter((a) => !shown.has(a.name));
  const skipped = all.length - artifacts.length;
  const [open, toggle] = useFold(detail.item.name, `stage-${stage}-details`, openDecisionClarification(detail, stage) !== undefined);
  if (all.length === 0) return null;
  if (artifacts.length === 0) {
    return (
      <Text size="xs" c="dimmed" mb="xs" data-stage-artifacts-elsewhere={stage}>
        Its output is shown in Action required.
      </Text>
    );
  }
  const View = stageView(artifacts.map((a) => a.type));
  return (
    <Stack gap={6} mb="xs" data-stage-artifacts={stage}>
      <div>
        <Button
          variant="subtle"
          size="compact-xs"
          color="gray"
          leftSection={open ? <IconChevronDown size={14} /> : <IconChevronRight size={14} />}
          onClick={toggle}
          aria-expanded={open}
        >
          {open ? "Hide details" : "Show details"}
        </Button>
        {skipped > 0 ? (
          <Text span size="xs" c="dimmed" ml="xs" data-stage-artifacts-elsewhere={stage}>
            {skipped} shown in Action required
          </Text>
        ) : null}
        <Collapse expanded={open} transitionDuration={0}>
          {open ? (
            <div data-stage-details>
              {View ? (
                <View stage={stage} artifacts={artifacts} detail={detail} />
              ) : (
                <Stack gap="md">
                  {artifacts.map((a) => (
                    <div key={a.name}>
                      <Text size="xs" c="dimmed" ff="monospace" mb={4}>
                        {a.type}
                      </Text>
                      <ArtifactPreview label={a.type}>
                        <SelectionLayer artifact={a}>
                          <StructuredArtifact artifact={a} />
                        </SelectionLayer>
                      </ArtifactPreview>
                    </div>
                  ))}
                </Stack>
              )}
            </div>
          ) : null}
        </Collapse>
      </div>
    </Stack>
  );
}
