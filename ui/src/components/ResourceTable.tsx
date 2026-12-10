"use client";

// The resource browser's list table (ADR-0130 §2). It is a client component because Mantine's `Table` (and its
// subcomponents) rely on client context; the server page fetches the resources and hands them in.

import { Badge, Card, Table, Text } from "@mantine/core";

import type { BrowsableKind, ResourceDoc } from "../lib/api";
import { phaseOf, resourceSummary } from "../lib/resource-view";
import { AnchorLink } from "./AppLink";
import { PhaseBadge } from "./PhaseBadge";

export function ResourceTable({ plural, scope, resources }: { plural: string; scope: BrowsableKind["scope"]; resources: ResourceDoc[] }) {
  const runtime = scope === "runtime";
  const href = (r: ResourceDoc) =>
    r.kind === "WorkItem" ? `/items/${encodeURIComponent(r.metadata.name)}` : `/resources/${plural}/${encodeURIComponent(r.metadata.name)}`;
  return (
    <Card p={0}>
      <Table verticalSpacing="sm" horizontalSpacing="md">
        <Table.Thead>
          <Table.Tr>
            <Table.Th>Name</Table.Th>
            <Table.Th>Summary</Table.Th>
            {runtime && <Table.Th>Phase</Table.Th>}
            <Table.Th>{runtime ? "Created" : "Version"}</Table.Th>
          </Table.Tr>
        </Table.Thead>
        <Table.Tbody>
          {resources.map((r) => (
            <Table.Tr key={`${r.metadata.namespace ?? "default"}/${r.metadata.name}`}>
              <Table.Td>
                <AnchorLink href={href(r)} size="sm" fw={500} underline="never">
                  {r.metadata.name}
                </AnchorLink>
                {r.metadata.namespace && r.metadata.namespace !== "default" && (
                  <Badge size="xs" variant="outline" color="gray" ml={6}>
                    {r.metadata.namespace}
                  </Badge>
                )}
              </Table.Td>
              <Table.Td>
                <Text size="sm" c="dimmed" lineClamp={2}>
                  {resourceSummary(r)}
                </Text>
              </Table.Td>
              {runtime && (
                <Table.Td>
                  {phaseOf(r) ? <PhaseBadge phase={phaseOf(r)} size="xs" /> : <Text size="xs" c="dimmed">—</Text>}
                </Table.Td>
              )}
              <Table.Td>
                <Text size="xs" c="dimmed" ff={runtime ? undefined : "monospace"}>
                  {runtime ? (r.metadata.creationTimestamp ?? "—") : (r.metadata.resourceVersion ?? "—")}
                </Text>
              </Table.Td>
            </Table.Tr>
          ))}
          {resources.length === 0 && (
            <Table.Tr>
              <Table.Td colSpan={4}>
                <Text ta="center" c="dimmed" py="xl">
                  No {plural} resources in this namespace.
                </Text>
              </Table.Td>
            </Table.Tr>
          )}
        </Table.Tbody>
      </Table>
    </Card>
  );
}
