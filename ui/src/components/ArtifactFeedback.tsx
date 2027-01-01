"use client";

// ArtifactFeedback shows an artifact with the notes a human left on it (ADR-0123 §3, ADR-0140): the body is selectable
// (select → Feedback or Ask, the SelectionLayer inside ArtifactBody) and each note is listed with its state — draft,
// submitted or addressed. A note is *about* a version; the artifact is never edited (ADR-0113 §1).

import { Badge, Card, Group, Stack, Text } from "@mantine/core";

import type { ArtifactSummary, FeedbackSummary } from "../lib/api";
import { ArtifactBody } from "./ItemPanels";

const STATE_COLOR = { draft: "yellow", submitted: "cyan", addressed: "lime" } as const;

export function noteState(note: FeedbackSummary): "draft" | "submitted" | "addressed" {
  return note.state ?? (note.submitted ? "submitted" : "draft");
}

export function ArtifactFeedback({
  artifact,
  notes = [],
  itemName,
}: {
  itemName: string;
  artifact: ArtifactSummary;
  notes?: FeedbackSummary[];
}) {
  return (
    <Stack gap="sm" data-artifact-feedback={artifact.name}>
      <ArtifactBody artifact={artifact} />
      {notes.length > 0 ? (
        <Stack gap="xs" data-feedback-notes="true">
          <Text size="xs" fw={600} c="dimmed" tt="uppercase">
            Notes ({notes.length})
          </Text>
          {notes.map((note) => (
            <Card key={note.name} padding="sm" data-feedback-note={note.name} data-feedback-state={noteState(note)}>
              {note.quote ? (
                <Text size="xs" c="dimmed" fs="italic" mb={4}>
                  “{note.quote}”
                </Text>
              ) : null}
              <Text size="sm">{note.comment}</Text>
              <Group gap="xs" mt={4}>
                <Badge size="xs" variant="light" color={STATE_COLOR[noteState(note)]}>
                  {noteState(note)}
                </Badge>
                {note.author ? (
                  <Text size="xs" c="dimmed">
                    {note.author}
                  </Text>
                ) : null}
              </Group>
            </Card>
          ))}
        </Stack>
      ) : null}
    </Stack>
  );
}
