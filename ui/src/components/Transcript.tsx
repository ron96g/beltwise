import { Badge, Card, Group, Stack, Text } from "@mantine/core";
import type { ReactNode } from "react";

import type { RunSummary, Transcript as TranscriptData, TranscriptEntry } from "../lib/api";
import { groupTranscript } from "../lib/view";
import { RunSelector } from "./RunSelector";

/**
 * Transcript renders a run's record with the factory-observed entries and the runtime-reported events kept visually
 * distinct with role labels (ADR-0105 §2, ADR-0080 §8). Given an item's runs it also shows a run selector. It is
 * presentational — props in — so it renders in tests inside a `MantineProvider`.
 */
export function Transcript({
  transcript,
  runs = [],
  selectedRun,
  itemName,
  live = false,
}: {
  transcript: TranscriptData;
  runs?: RunSummary[];
  selectedRun?: string;
  itemName?: string;
  /** Follow mode (ADR-0152): the newest tool call is highlighted and the view stays at the end. */
  live?: boolean;
}) {
  const { observed, reported } = groupTranscript(transcript);
  const current = live ? [...observed, ...reported].filter((e) => e.role.startsWith("tool")).sort((a, b) => (a.at ?? "").localeCompare(b.at ?? "")).at(-1) : undefined;
  return (
    <Card mt="md">
      <Group justify="space-between" mb="sm">
        <Text fw={600} size="sm">
          Transcript · {transcript.run}
        </Text>
        <Text size="xs" c="dimmed">
          {observed.length} observed · {reported.length} reported
        </Text>
      </Group>

      {runs.length > 0 && itemName ? (
        <RunSelector runs={runs} selected={selectedRun ?? transcript.run} itemName={itemName} />
      ) : null}

      {/* The `observed`/`reported` class names are the semantic markers of the two records (ADR-0080 §8); the region
          roles name them so they can be asserted (and reached) by role. */}
      <div className="observed" role="region" aria-label="Observed (factory)">
        <RecordHeading>Observed (factory)</RecordHeading>
        {observed.length === 0 ? (
          <Text size="sm" c="dimmed" fs="italic">
            No observed entries.
          </Text>
        ) : (
          <RecordList entries={observed} accent="var(--mantine-color-cyan-6)" current={current} />
        )}
      </div>

      <div className="reported" role="region" aria-label="Reported (runtime)">
        <RecordHeading>Reported (runtime)</RecordHeading>
        {reported.length === 0 ? (
          <Text size="sm" c="dimmed" fs="italic">
            No reported events.
          </Text>
        ) : (
          <RecordList entries={reported} accent="var(--mantine-color-yellow-6)" current={current} />
        )}
      </div>
    </Card>
  );
}

function RecordHeading({ children }: { children: ReactNode }) {
  return (
    <Text size="xs" fw={600} c="dimmed" tt="uppercase" mt="sm" mb="xs">
      {children}
    </Text>
  );
}

/** RecordList renders one record's entries: each with its role label and verbatim content, marked by a coloured edge. */
function RecordList({ entries, accent, current }: { entries: TranscriptEntry[]; accent: string; current?: TranscriptEntry }) {
  return (
    <Stack gap={0} style={{ border: "1px solid var(--mantine-color-default-border)", borderLeft: `4px solid ${accent}` }}>
      {entries.map((entry) => (
        <Group
          key={entry.seq}
          gap="sm"
          wrap="nowrap"
          align="flex-start"
          px="sm"
          py={6}
          style={{
            borderBottom: "1px solid var(--mantine-color-default-border)",
            background: entry === current ? "var(--mantine-color-yellow-light)" : undefined,
          }}
          data-current-tool={entry === current || undefined}
        >
          <Text size="xs" fw={600} c="dimmed" ff="monospace" style={{ flexShrink: 0 }}>
            {entry.role}
          </Text>
          <ToolAnswerBadge entry={entry} />
          <Text size="xs" ff="monospace" className="sf-pre">
            {entry.content}
          </Text>
        </Group>
      ))}
    </Stack>
  );
}

/**
 * The factory's verdict on a tool call (ADR-0176 §4): an observed `tool-result:<name>` entry is the tool's own answer,
 * so a refusal or an error is visible at a glance — the runtime's reported `ok` means only that the transport worked.
 */
export function toolAnswer(entry: TranscriptEntry): "accepted" | "duplicate" | "refused" | "error" | undefined {
  if (!entry.role.startsWith("tool-result:")) return undefined;
  try {
    const a = JSON.parse(entry.content) as { accepted?: unknown; duplicate?: unknown; error?: unknown };
    if (a.error !== undefined) return "error";
    if (a.duplicate === true) return "duplicate";
    if (a.accepted === false) return "refused";
    return "accepted";
  } catch {
    return undefined;
  }
}

const ANSWER_COLOR = { accepted: "green", duplicate: "gray", refused: "orange", error: "red" } as const;

function ToolAnswerBadge({ entry }: { entry: TranscriptEntry }) {
  const answer = toolAnswer(entry);
  if (!answer) return null;
  return (
    <Badge size="xs" variant="light" color={ANSWER_COLOR[answer]} style={{ flexShrink: 0 }} data-tool-answer={answer}>
      {answer}
    </Badge>
  );
}
