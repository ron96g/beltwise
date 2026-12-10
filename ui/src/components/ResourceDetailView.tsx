"use client";

// The resource browser's detail view (ADR-0130 §2), ported from v1's `resources/[plural]/[name]` page: a title with the
// kind and phase badges and an owning work-item link, and tabs for the authored body (an Agent's prompt / a Skill's
// instructions) and the resource's YAML. It is a client component (Mantine `Tabs` is interactive) fed by the server
// page, so the browser never reads the control plane directly.

import { Badge, Card, Code, Group, Stack, Tabs, Text, Title } from "@mantine/core";

import type { ResourceDoc } from "../lib/api";
import { bodyOf, phaseOf, workItemOf } from "../lib/resource-view";
import { AnchorLink } from "./AppLink";
import { MarkdownView } from "./Markdown";
import { PhaseBadge } from "./PhaseBadge";

export function ResourceDetailView({ plural, doc, yaml }: { plural: string; doc: ResourceDoc; yaml: string }) {
  const body = bodyOf(doc);
  const phase = phaseOf(doc);
  const workItem = workItemOf(doc);
  return (
    <Stack gap="lg">
      <AnchorLink href={`/resources/${plural}`} size="sm" underline="never">
        ← {doc.kind}
      </AnchorLink>
      <Group gap="sm" align="center">
        <Title order={2}>{doc.metadata.name}</Title>
        <Badge variant="light">{doc.kind}</Badge>
        {phase && <PhaseBadge phase={phase} />}
        {workItem && (
          <AnchorLink href={`/items/${encodeURIComponent(workItem)}`} size="sm">
            work item: {workItem}
          </AnchorLink>
        )}
      </Group>
      <Card>
        <Tabs defaultValue={body ? "body" : "yaml"}>
          <Tabs.List>
            {body && <Tabs.Tab value="body">Prompt / body</Tabs.Tab>}
            <Tabs.Tab value="yaml">YAML</Tabs.Tab>
          </Tabs.List>
          {body && (
            <Tabs.Panel value="body" pt="md">
              <MarkdownView>{body}</MarkdownView>
            </Tabs.Panel>
          )}
          <Tabs.Panel value="yaml" pt="md">
            <Code block style={{ whiteSpace: "pre" }}>
              {yaml}
            </Code>
          </Tabs.Panel>
        </Tabs>
      </Card>
      <Text size="xs" c="dimmed">
        Read-only. Definitions are authored in Git and applied as resources; only controllers write status.
      </Text>
    </Stack>
  );
}
