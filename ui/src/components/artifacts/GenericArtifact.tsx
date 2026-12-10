import { Badge, Card, Group, List, Stack, Table, Text } from "@mantine/core";

import type { ViewNode } from "../../lib/artifact-view";
import { MarkdownView } from "../Markdown";

/** GenericArtifact renders a schema-driven view tree (ADR-0137 §2): sections, lists, tables, cards and badges. */
export function GenericArtifact({ node }: { node: ViewNode }) {
  return (
    <div data-generic-artifact>
      <ViewNodeView node={node} depth={0} />
    </div>
  );
}

function Label({ node, depth }: { node: ViewNode; depth: number }) {
  if (!node.label) return null;
  return (
    <Text fw={600} size={depth === 0 ? "md" : "sm"} title={node.description}>
      {node.label}
    </Text>
  );
}

function ViewNodeView({ node, depth }: { node: ViewNode; depth: number }) {
  switch (node.kind) {
    case "empty":
      return (
        <Group gap="xs">
          <Label node={node} depth={depth} />
          <Text size="sm" c="dimmed" fs="italic">
            none
          </Text>
        </Group>
      );
    case "value":
      return (
        <Group gap="xs" wrap="nowrap" align="baseline">
          {node.label ? (
            <Text size="sm" fw={600}>
              {node.label}:
            </Text>
          ) : null}
          <Text size="sm">{node.value}</Text>
        </Group>
      );
    case "enum":
      return (
        <Group gap="xs" align="center">
          {node.label ? (
            <Text size="sm" fw={600}>
              {node.label}:
            </Text>
          ) : null}
          <Badge variant="light" color="cyan">
            {node.value}
          </Badge>
        </Group>
      );
    case "text":
      return (
        <div>
          <Label node={node} depth={depth} />
          <MarkdownView>{node.text}</MarkdownView>
        </div>
      );
    case "list":
      return (
        <div>
          <Label node={node} depth={depth} />
          <List size="sm" spacing={2}>
            {node.items.map((item, i) => (
              <List.Item key={i}>{item.kind === "text" ? <MarkdownView>{item.text}</MarkdownView> : <ViewNodeView node={item} depth={depth + 1} />}</List.Item>
            ))}
          </List>
        </div>
      );
    case "table":
      return (
        <div>
          <Label node={node} depth={depth} />
          <Table withTableBorder striped>
            <Table.Thead>
              <Table.Tr>
                {node.columns.map((c) => (
                  <Table.Th key={c.key}>{c.label}</Table.Th>
                ))}
              </Table.Tr>
            </Table.Thead>
            <Table.Tbody>
              {node.rows.map((row, i) => (
                <Table.Tr key={i}>
                  {node.columns.map((c) => (
                    <Table.Td key={c.key}>{row[c.key]}</Table.Td>
                  ))}
                </Table.Tr>
              ))}
            </Table.Tbody>
          </Table>
        </div>
      );
    case "cards":
      return (
        <Stack gap="xs">
          <Label node={node} depth={depth} />
          {node.items.map((item, i) => (
            <Card key={i} withBorder padding="sm">
              <ViewNodeView node={item} depth={depth + 1} />
            </Card>
          ))}
        </Stack>
      );
    case "object":
      return (
        <Stack gap="sm">
          <Label node={node} depth={depth} />
          <Stack gap="sm" pl={depth > 0 && node.label ? "sm" : 0}>
            {node.fields.map((f, i) => (
              <ViewNodeView key={i} node={f} depth={depth + 1} />
            ))}
          </Stack>
        </Stack>
      );
  }
}
