import { Badge, Group, Stack, Text } from "@mantine/core";
import Link from "next/link";

import type { ItemSummary } from "../../lib/api";
import { entryState, columnFor, sortTime, type BoardSort } from "../../lib/board";
import { shortMessage } from "../../lib/view";
import { TimeAgo } from "../TimeAgo";
import classes from "./board.module.css";

/**
 * BoardEntry is one entry on the board (ADR-0194 §3, amended): a quiet card and link to the item detail. Colour carries state only where a
 * human should look (Needs you, Blocked, Failed); the workflow-phase badge stays neutral, Done/Closed is faded, and only
 * a Running entry gets the flow line at its left edge.
 */
export function BoardEntry({ item, sort = "updated" }: { item: ItemSummary; sort?: BoardSort }) {
  const title = item.title || item.name;
  const state = entryState(item.phase);
  const running = item.phase === "Running";
  const done = columnFor(item.phase) === "done";
  const className = [classes.entry, running ? classes.running : "", done ? classes.faded : ""].filter(Boolean).join(" ");
  const repo = (item.repositoryRefs ?? []).map((r) => r.name).join(", ");
  const attention = state && state.color !== "gray";
  return (
    <Link
      href={`/items/${encodeURIComponent(item.name)}`}
      className={className}
      data-board-entry={item.name}
      data-phase={item.phase}
      data-running={running ? "true" : undefined}
      data-faded={done ? "true" : undefined}
    >
      <Stack gap={4}>
        <Text size="sm" fw={600} lineClamp={2} title={title} data-entry-title>
          {title}
        </Text>
        <Text size="xs" c="dimmed" ff="monospace" truncate="end" data-entry-name>
          {item.name}
        </Text>
        <Group gap={6} wrap="wrap">
          {item.workflowPhase ? (
            <Text size="xs" c="dimmed" tt="uppercase" fw={500} data-entry-workflow-phase>
              {item.workflowPhase}
            </Text>
          ) : null}
          {state && attention ? (
            <Badge size="xs" variant="light" color={state.color} radius="sm" data-entry-state={state.label}>
              {state.label}
            </Badge>
          ) : state ? (
            <Text size="xs" c="dimmed" data-entry-state={state.label}>
              {state.label}
            </Text>
          ) : null}
        </Group>
        {attention && item.message ? (
          <Text size="xs" c={`${state.color}.4`} truncate="end" title={item.message} data-entry-reason>
            {shortMessage(item.message)}
          </Text>
        ) : null}
        <Group gap={6} wrap="nowrap" justify="space-between">
          <Text size="xs" c="dimmed" truncate="end" data-entry-meta>
            {[item.stage, repo].filter(Boolean).join(" · ")}
          </Text>
          <Text
            size="xs"
            c="dimmed"
            style={{ whiteSpace: "nowrap" }}
            title={item.createdAt ? `created ${new Date(item.createdAt).toLocaleString()}` : undefined}
            data-entry-time={sort}
          >
            <TimeAgo iso={sortTime(item, sort)} prefix={sort === "updated" ? "updated " : ""} />
          </Text>
        </Group>
      </Stack>
    </Link>
  );
}
