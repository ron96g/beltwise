"use client";

// A design's stage-card summary (ADR-0146): its heading and how many Mermaid diagrams it carries. The diagrams
// themselves render in the stage's details, so folding the card hides them.

import { Badge, Group, Text } from "@mantine/core";

import { markdownSummary } from "./summaries";
import type { ArtifactSummarizer } from "./registry";

/** firstMermaid returns the first ```mermaid block of a Markdown artifact (with its fences), or "". */
export function firstMermaid(md: string): string {
  return /```mermaid[ \t]*\n[\s\S]*?\n?```/.exec(md)?.[0] ?? "";
}

/** countMermaid counts the ```mermaid blocks of a Markdown artifact. */
export function countMermaid(md: string): number {
  return md.match(/```mermaid[ \t]*\n/g)?.length ?? 0;
}

export const diagramSummary: ArtifactSummarizer = ({ artifact }) => {
  const diagrams = countMermaid(artifact.content);
  return (
    <Group gap="xs" wrap="nowrap" data-diagram-summary>
      <Text size="sm" lineClamp={2}>
        {markdownSummary(artifact.content.replace(/```[\s\S]*?```/g, ""))}
      </Text>
      {diagrams ? (
        <Badge variant="light" color="cyan" style={{ flexShrink: 0 }}>
          {diagrams} {diagrams === 1 ? "diagram" : "diagrams"}
        </Badge>
      ) : null}
    </Group>
  );
};
