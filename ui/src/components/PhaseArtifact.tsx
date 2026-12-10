"use client";

import { Badge, Card, Group, Text } from "@mantine/core";

import type { FeedbackSummary, ItemDetail } from "../lib/api";
import { STAGE_STATUS_COLOR, type PhaseArtifact, type PhaseView } from "../lib/phase";
import { TimeAgo } from "./TimeAgo";
import { ArtifactFeedback } from "./ArtifactFeedback";
import { ArtifactPreview } from "./ArtifactPreview";
import { artifactSummarizer } from "./artifacts";
import { genericSummary, markdownSummary, parsedValue } from "./artifacts/summaries";
import { FoldCard } from "./FoldCard";
import { MarkdownView } from "./Markdown";

// PhaseArtifactView shows one phase's single main artifact (ADR-0112 §1) in a foldable card (ADR-0139 §3): a status line
// and a one-glance summary are always visible; the artifact itself is folded by default when the phase already shows
// its stage cards (they carry the same artifact), so the page stays short. A real typed artifact is annotatable
// (ADR-0123).

/** The id of the phase artifact panel, referenced by each phase tab's `aria-controls` (a11y). */
export const PHASE_PANEL_ID = "phase-artifact-panel";

export function PhaseArtifactView({
  phase,
  artifact,
  itemName,
  notes = [],
  detail,
  defaultOpen = true,
}: {
  phase?: PhaseView;
  artifact: PhaseArtifact;
  /** The item the notes belong to; when set, a real artifact becomes annotatable (ADR-0123). */
  itemName?: string;
  notes?: FeedbackSummary[];
  /** The item, for the artifact's summary line. */
  detail?: ItemDetail;
  defaultOpen?: boolean;
}) {
  if (!phase) {
    return (
      <Card mb="md" id={PHASE_PANEL_ID} role="tabpanel">
        <Text c="dimmed" fs="italic">
          This item has no workflow phases.
        </Text>
      </Card>
    );
  }
  const annotatable = artifact.kind === "artifact" && artifact.artifact !== undefined && itemName !== undefined;
  const typed = artifact.artifact;
  const Summary = typed ? (artifactSummarizer(typed.type) ?? genericSummary) : undefined;
  const summary =
    artifact.kind === "empty" ? null : typed && Summary && detail ? (
      <Summary artifact={typed} value={parsedValue(typed)} detail={detail} />
    ) : (
      <Text size="sm" lineClamp={2}>
        {markdownSummary(artifact.markdown)}
      </Text>
    );
  return (
    <FoldCard
      mb="md"
      item={itemName}
      card={`phase-${phase.name}`}
      label={`phase ${phase.name}`}
      defaultOpen={defaultOpen}
      cardProps={{ id: PHASE_PANEL_ID, role: "tabpanel", "aria-labelledby": `phase-tab-${phase.name}`, "data-phase": phase.name }}
      header={
        <Group gap="sm" wrap="nowrap">
          <Text fw={600}>{phase.name}</Text>
          <Badge size="sm" variant="light" color={STAGE_STATUS_COLOR[phase.status]}>
            {phase.status}
          </Badge>
          {artifact.kind !== "empty" ? (
            <Text size="xs" c="dimmed">
              {artifact.source}
            </Text>
          ) : null}
        </Group>
      }
      right={
        artifact.at ? (
          <Text size="xs" c="dimmed">
            <TimeAgo iso={artifact.at} />
          </Text>
        ) : undefined
      }
      summary={summary ? <div data-phase-summary>{summary}</div> : undefined}
      summaryOnlyFolded
    >
      <div style={{ borderTop: `3px solid var(--mantine-color-${STAGE_STATUS_COLOR[phase.status]}-6)`, paddingTop: 8 }}>
        {artifact.kind === "empty" ? (
          <Text c="dimmed" fs="italic" data-empty="true">
            Nothing produced in this phase yet.
          </Text>
        ) : annotatable ? (
          <ArtifactFeedback itemName={itemName!} artifact={artifact.artifact!} notes={notes} />
        ) : (
          <ArtifactPreview label={`phase ${phase.name}`}>
            <MarkdownView>{artifact.markdown}</MarkdownView>
          </ArtifactPreview>
        )}
      </div>
    </FoldCard>
  );
}
