"use client";

// The feedback bar (ADR-0140 §2): while an item has draft notes, a sticky bar says how many and what submitting them
// will do ("Submit will reject gate review-verdict and send the item back to analyze." / "…restart stage plan."); a
// drawer lists the drafts to edit or delete; Submit sends them as one batch after a confirm. The live update then
// moves the view.

import { Affix, Button, Card, Drawer, Group, Modal, Stack, Text, Textarea } from "@mantine/core";
import { notifications } from "@mantine/notifications";
import { useRouter } from "next/navigation";
import { useState } from "react";

import type { FeedbackSummary, ItemDetail } from "../lib/api";
import { changeDraft, submitDrafts } from "../lib/api";
import { primary } from "./PrimaryHint";

export function FeedbackBar({ detail }: { detail: ItemDetail }) {
  const router = useRouter();
  const drafts = (detail.feedback ?? []).filter((f) => !f.submitted);
  const [drawer, setDrawer] = useState(false);
  const [confirm, setConfirm] = useState(false);
  const [busy, setBusy] = useState(false);
  if (drafts.length === 0) return null;
  const plan = detail.feedbackPlan;

  const submit = async () => {
    setBusy(true);
    try {
      const done = await submitDrafts(detail.item.name);
      notifications.show({ message: `Feedback submitted: ${done.summary.replace(/^Submit will /, "")}`, color: "lime" });
      setConfirm(false);
      setDrawer(false);
      router.refresh();
    } catch (e) {
      notifications.show({ message: e instanceof Error ? e.message : "the feedback could not be submitted", color: "red" });
    } finally {
      setBusy(false);
    }
  };

  return (
    <>
      <Affix position={{ bottom: 20, left: "50%" }} style={{ transform: "translateX(-50%)" }} zIndex={150}>
        <Card shadow="lg" withBorder padding="sm" data-feedback-bar style={{ borderColor: "var(--mantine-color-yellow-6)" }}>
          <Group gap="sm" wrap="nowrap">
            <Text size="sm" fw={600} data-feedback-count>
              {drafts.length} draft note{drafts.length === 1 ? "" : "s"}
            </Text>
            {plan ? (
              <Text size="xs" c="dimmed" data-feedback-plan>
                {plan.summary}
              </Text>
            ) : null}
            <Button size="xs" variant="default" onClick={() => setDrawer(true)}>
              Review drafts
            </Button>
            <Button size="xs" color="yellow" onClick={() => setConfirm(true)}>
              Submit feedback
            </Button>
          </Group>
        </Card>
      </Affix>

      <Drawer opened={drawer} onClose={() => setDrawer(false)} position="right" title="Draft notes" size="md">
        <Stack gap="sm" data-feedback-drafts>
          {drafts.map((d) => (
            <DraftCard key={d.name} draft={d} onChanged={() => router.refresh()} />
          ))}
        </Stack>
      </Drawer>

      <Modal opened={confirm} onClose={() => setConfirm(false)} title="Submit your feedback?" centered>
        <Text size="sm" mb="xs">
          {drafts.length} note{drafts.length === 1 ? "" : "s"} will be submitted together.
        </Text>
        {plan ? (
          <Text size="sm" fw={600} mb="md" data-feedback-plan-confirm>
            {plan.summary}
          </Text>
        ) : null}
        <Group justify="flex-end">
          <Button variant="default" onClick={() => setConfirm(false)}>
            Cancel
          </Button>
          <Button color="yellow" loading={busy} onClick={submit} {...primary()}>
            Confirm and submit
          </Button>
        </Group>
      </Modal>
    </>
  );
}

function DraftCard({ draft, onChanged }: { draft: FeedbackSummary; onChanged: () => void }) {
  const [editing, setEditing] = useState(false);
  const [comment, setComment] = useState(draft.comment);
  const [busy, setBusy] = useState(false);
  const act = async (action: "edit" | "delete") => {
    setBusy(true);
    try {
      await changeDraft(draft.name, action, action === "edit" ? comment.trim() : undefined);
      setEditing(false);
      onChanged();
    } catch (e) {
      notifications.show({ message: e instanceof Error ? e.message : "the draft could not be changed", color: "red" });
    } finally {
      setBusy(false);
    }
  };
  return (
    <Card withBorder padding="sm" data-draft={draft.name} data-primary-scope>
      <Text size="xs" c="dimmed" mb={4}>
        {draft.stage}
        {draft.step && draft.step !== draft.stage ? ` · ${draft.step}` : ""} · {draft.target}
      </Text>
      {draft.quote ? (
        <Text size="xs" fs="italic" c="dimmed" mb={4}>
          “{draft.quote}”
        </Text>
      ) : null}
      {editing ? (
        <Textarea autosize minRows={2} label="Your note" value={comment} onChange={(e) => setComment(e.currentTarget.value)} />
      ) : (
        <Text size="sm">{draft.comment}</Text>
      )}
      <Group gap="xs" mt="xs" justify="flex-end">
        {editing ? (
          <Button size="xs" loading={busy} disabled={!comment.trim()} onClick={() => act("edit")} {...primary()}>
            Save
          </Button>
        ) : (
          <Button size="xs" variant="default" onClick={() => setEditing(true)}>
            Edit
          </Button>
        )}
        <Button size="xs" variant="subtle" color="red" loading={busy} onClick={() => act("delete")}>
          Delete
        </Button>
      </Group>
    </Card>
  );
}
