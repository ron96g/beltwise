import { Badge as MantineBadge, Group, Table, Text, Tooltip } from "@mantine/core";
import { IconHandStop } from "@tabler/icons-react";

import type { ItemSummary } from "../lib/api";
import { needsHuman } from "../lib/action";
import { checkTone, filterItems, phaseTone, shortMessage, summariseCheck } from "../lib/view";
import { AnchorLink } from "./AppLink";
import { Badge } from "./Badge";
import { EmptyState } from "./EmptyState";

/**
 * ItemsList renders the dashboard's items list (ADR-0105 §2, ADR-0106 §1): a phase badge, the item's evidence
 * (`lastCheck`) and the item count, narrowed by an optional search query. It is presentational — props in, no fetching —
 * so it renders in tests inside a `MantineProvider`. Item links use Next's client-side router (ADR-0111 §1), so opening
 * an item keeps the shell (and the assistant) mounted.
 */
export function ItemsList({ items, query = "" }: { items: ItemSummary[]; query?: string }) {
  if (items.length === 0) {
    return <EmptyState title="No work items" hint="Items appear here as soon as they are created." />;
  }
  const shown = filterItems(items, query);
  if (shown.length === 0) {
    return <EmptyState title={`No items match “${query.trim()}”`} hint="Try a different search term." />;
  }
  return (
    <>
      <Text size="sm" c="dimmed" mb="sm">
        {shown.length} of {items.length} item{items.length === 1 ? "" : "s"}
      </Text>
      <Table highlightOnHover withTableBorder verticalSpacing="xs">
        <Table.Thead>
          <Table.Tr>
            <Table.Th>Item</Table.Th>
            <Table.Th>Phase</Table.Th>
            <Table.Th>Stage</Table.Th>
            <Table.Th>Workflow</Table.Th>
            <Table.Th>Evidence</Table.Th>
            <Table.Th>Message</Table.Th>
          </Table.Tr>
        </Table.Thead>
        <Table.Tbody>
          {shown.map((item) => {
            const title = item.title || item.name;
            const failed = item.phase === "Failed" || item.phase === "Blocked";
            const evidence = summariseCheck(item.lastCheck);
            return (
              <Table.Tr key={item.name} data-item-row={item.name}>
                <Table.Td miw={240} maw={360}>
                  <Text component="div" size="sm" lineClamp={2} title={title} data-item-title>
                    <AnchorLink href={`/items/${encodeURIComponent(item.name)}`} fw={600} underline="never">
                      {title}
                    </AnchorLink>
                  </Text>
                </Table.Td>
                <Table.Td w="1%">
                  <Group gap={6} wrap="nowrap">
                    <Badge label={item.phase || "—"} tone={phaseTone(item.phase)} />
                    {item.outdated ? (
                      <MantineBadge color="orange" variant="outline" size="sm" data-outdated-badge title="The source has a newer revision" styles={NOCLIP}>
                        outdated
                      </MantineBadge>
                    ) : null}
                    {needsHuman(item) ? (
                      <Tooltip label="Action required">
                        <MantineBadge color="orange" variant="filled" size="sm" circle data-action-required-badge aria-label="Action required" title="Action required">
                          <IconHandStop size={12} aria-hidden />
                        </MantineBadge>
                      </Tooltip>
                    ) : null}
                  </Group>
                </Table.Td>
                <Table.Td w="1%">
                  <Text size="xs" ff="monospace" style={NOWRAP} c={item.stage ? undefined : "dimmed"}>
                    {item.stage || "—"}
                  </Text>
                </Table.Td>
                <Table.Td w="1%">
                  <Text size="xs" ff="monospace" style={NOWRAP} c={item.workflowRef?.name ? undefined : "dimmed"}>
                    {item.workflowRef?.name || "—"}
                  </Text>
                </Table.Td>
                <Table.Td w="1%">
                  <Tooltip label={evidence} multiline maw={420}>
                    <MantineBadge variant="light" size="sm" color={TONE[checkTone(item.lastCheck)]} title={evidence} styles={NOCLIP} data-evidence-chip>
                      {item.lastCheck ? `${item.lastCheck.name}: ${item.lastCheck.result}` : "No check yet"}
                    </MantineBadge>
                  </Tooltip>
                </Table.Td>
                <Table.Td maw={0} w="35%">
                  {item.message ? (
                    <Tooltip label={item.message} multiline maw={520} style={{ wordBreak: "break-word" }}>
                      <Text size="sm" c={failed ? "red" : "dimmed"} truncate="end" title={item.message} data-item-message>
                        {shortMessage(item.message)}
                      </Text>
                    </Tooltip>
                  ) : null}
                </Table.Td>
              </Table.Tr>
            );
          })}
        </Table.Tbody>
      </Table>
    </>
  );
}

const NOWRAP = { whiteSpace: "nowrap" } as const;
const NOCLIP = { root: { maxWidth: "none", overflow: "visible", flexShrink: 0 }, label: { overflow: "visible", textOverflow: "clip" } };
const TONE = { neutral: "gray", info: "cyan", success: "lime", warning: "yellow", danger: "red" } as const;
