"use client";

// The item's source freshness (ADR-0141): a "Refresh from source" icon button with the last-checked time, and — when the
// source moved on (a pull request got new commits) — a banner with the compare link and a **Re-review at latest**
// button behind a confirm. The pinned revision moves only by a human's re-review, or — when the repository opts in —
// by the automatic re-review before the verdict (ADR-0211), which the banner then announces.

import {
  ActionIcon,
  Alert,
  Anchor,
  Button,
  Group,
  Modal,
  Text,
  Tooltip,
} from "@mantine/core";
import { notifications } from "@mantine/notifications";
import { IconGitPullRequest, IconRefresh } from "@tabler/icons-react";
import { useRouter } from "next/navigation";
import { useState } from "react";

import type { ItemSummary } from "../lib/api";
import { compareURL, reReviewAtLatest, refreshFromSource } from "../lib/api";
import { TimeAgo } from "./TimeAgo";
import { primary } from "./PrimaryHint";

const short = (sha?: string) => (sha ? sha.slice(0, 7) : "");
const clock = (iso?: string) =>
  iso ? new Date(iso).toISOString().slice(11, 16) : "";

/** RefreshFromSource is the header's icon button; it shows when the source was last checked. */
export function RefreshFromSource({ item }: { item: ItemSummary }) {
  const router = useRouter();
  const [busy, setBusy] = useState(false);
  if (!item.externalRef) return null;
  const checked = item.upstream?.observedAt;
  const refresh = async () => {
    setBusy(true);
    try {
      const res = await refreshFromSource(item.name);
      notifications.show({
        message: res.changed
          ? `${item.name}: the source has a new revision (${short(res.latest?.revision)})`
          : `${item.name}: up to date with the source`,
        color: res.changed ? "orange" : "lime",
      });
      router.refresh();
    } catch (e) {
      notifications.show({
        message: e instanceof Error ? e.message : "the refresh failed",
        color: "red",
      });
    } finally {
      setBusy(false);
    }
  };
  return (
    <Group gap={4} wrap="nowrap" data-source-freshness>
      <Tooltip label="Refresh from source" withArrow>
        <ActionIcon
          variant="default"
          size="lg"
          loading={busy}
          onClick={refresh}
          aria-label="Refresh from source"
        >
          <IconRefresh size={16} />
        </ActionIcon>
      </Tooltip>
      {checked ? (
        <Text size="xs" c="dimmed" data-last-checked>
          <TimeAgo iso={checked} prefix="checked " />
        </Text>
      ) : null}
    </Group>
  );
}

/** OutdatedBanner says the source moved on and offers the re-review at the latest revision. */
export function OutdatedBanner({ item }: { item: ItemSummary }) {
  const router = useRouter();
  const [confirm, setConfirm] = useState(false);
  const [busy, setBusy] = useState(false);
  const latest = item.upstream?.revision;
  if (!item.outdated || !latest || !item.revision) return null;
  const compare = compareURL(item.externalRef?.url, item.revision, latest);
  const rereview = async () => {
    setBusy(true);
    try {
      const res = await reReviewAtLatest(item.name);
      notifications.show({
        message: `${item.name}: re-reviewing at ${short(res.to)}`,
        color: "lime",
      });
      setConfirm(false);
      router.refresh();
    } catch (e) {
      notifications.show({
        message:
          e instanceof Error ? e.message : "the re-review could not start",
        color: "red",
      });
    } finally {
      setBusy(false);
    }
  };
  return (
    <Alert
      color="orange"
      variant="light"
      icon={<IconGitPullRequest size={18} />}
      mb="md"
      data-outdated-banner
      title={`The pull request has new commits (${short(item.revision)} → ${short(latest)}${item.upstream?.updatedAt ? `, updated ${clock(item.upstream.updatedAt)}` : ""})`}
    >
      <Group justify="space-between" wrap="wrap">
        <Text size="sm">
          This review is pinned at {short(item.revision)}.{" "}
          {item.autoRebase ? (
            <span data-auto-rebase>
              The factory re-reviews at {short(latest)} automatically once the
              pull request stops moving, unless the verdict is already decided.
            </span>
          ) : (
            "Re-review at the latest revision to review the new commits."
          )}
          {compare ? (
            <>
              {" "}
              <Anchor
                href={compare}
                target="_blank"
                rel="noreferrer noopener"
                data-compare-link
              >
                See what changed
              </Anchor>
            </>
          ) : null}
        </Text>
        <Button color="orange" size="xs" onClick={() => setConfirm(true)}>
          Re-review at latest
        </Button>
      </Group>
      <Modal
        opened={confirm}
        onClose={() => setConfirm(false)}
        title="Re-review at the latest revision?"
        centered
      >
        <Text size="sm" mb="md">
          The item is re-pinned at {short(latest)} and restarts from its first
          stage. The current review (its runs, artifacts and open decisions) is
          superseded and kept as history; nothing is posted for{" "}
          {short(item.revision)}.
        </Text>
        <Group justify="flex-end">
          <Button variant="default" onClick={() => setConfirm(false)}>
            Cancel
          </Button>
          <Button color="orange" loading={busy} onClick={rereview} {...primary()}>
            Confirm re-review
          </Button>
        </Group>
      </Modal>
    </Alert>
  );
}
