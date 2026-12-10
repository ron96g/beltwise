import { Alert, Badge, Group, List, Stack, Table, Text } from "@mantine/core";
import { IconAlertTriangle } from "@tabler/icons-react";

import { asVerificationReport, codeRefs, OUTCOME_COLOR, reportSummary, STATUS_COLOR, statusLabel } from "../../lib/verification-report";
import { MarkdownView } from "../Markdown";
import { GenericArtifact } from "./GenericArtifact";
import { buildView } from "../../lib/artifact-view";
import type { ArtifactRenderer, ArtifactSummarizer } from "./registry";
import { genericSummary } from "./summaries";

/** VerificationReportView renders a `verification-report` (ADR-0159): verdict and commit, the criteria trace, the gaps. */
export const VerificationReportView: ArtifactRenderer = (props) => {
  const r = asVerificationReport(props.value);
  // Not the v1 shape: the schema-driven view, never a crash.
  if (!r) return <GenericArtifact node={buildView(props.value, props.schema)} />;
  return (
    <Stack gap="md" data-verification-report>
      <Group gap="xs">
        <Text fw={600}>Outcome</Text>
        <Badge size="lg" color={OUTCOME_COLOR[r.outcome] ?? "gray"} data-outcome>
          {r.outcome}
        </Badge>
        {r.commit ? (
          <Text size="sm" ff="monospace" c="dimmed" data-commit>
            {r.commit.slice(0, 12)}
          </Text>
        ) : null}
        {r.repositories?.map((repo) => (
          <Badge key={repo} variant="outline" color="gray" size="sm">
            {repo}
          </Badge>
        ))}
      </Group>
      <Text size="sm" c="dimmed" data-report-counts>
        {reportSummary(r)}
      </Text>
      {r.evidenceSummary ? <MarkdownView>{codeRefs(r.evidenceSummary)}</MarkdownView> : null}
      <Table striped withTableBorder data-report-criteria>
        <Table.Thead>
          <Table.Tr>
            <Table.Th>Criterion</Table.Th>
            <Table.Th>Status</Table.Th>
            <Table.Th>Evidence</Table.Th>
          </Table.Tr>
        </Table.Thead>
        <Table.Tbody>
          {r.criteria.map((c, i) => (
            <Table.Tr key={`${c.id}-${i}`} data-criterion={c.id}>
              <Table.Td valign="top">
                <Text size="sm" fw={600} ff="monospace">
                  {c.id}
                </Text>
                {c.description ? <Text size="xs" c="dimmed">{c.description}</Text> : null}
              </Table.Td>
              <Table.Td valign="top">
                <Badge color={STATUS_COLOR[c.status]} variant="light" data-status={c.status}>
                  {statusLabel(c.status)}
                </Badge>
              </Table.Td>
              <Table.Td valign="top">
                <MarkdownView>{codeRefs(c.evidence ?? "")}</MarkdownView>
                {[...(c.checks ?? []), ...(c.manualReviews ?? [])].length ? (
                  <Group gap={4}>
                    {(c.checks ?? []).map((k) => (
                      <Badge key={k} size="xs" variant="outline" color="cyan">{k}</Badge>
                    ))}
                    {(c.manualReviews ?? []).map((k) => (
                      <Badge key={k} size="xs" variant="outline" color="violet">{k}</Badge>
                    ))}
                  </Group>
                ) : null}
              </Table.Td>
            </Table.Tr>
          ))}
        </Table.Tbody>
      </Table>
      {r.gaps.length ? (
        <Alert color="yellow" variant="light" title={`Gaps (${r.gaps.length})`} icon={<IconAlertTriangle size={16} />} data-report-gaps>
          <List size="sm">
            {r.gaps.map((g, i) => (
              <List.Item key={i}>
                <MarkdownView>{codeRefs(g)}</MarkdownView>
              </List.Item>
            ))}
          </List>
        </Alert>
      ) : null}
    </Stack>
  );
};

/** verificationSummary is the stage-card line; a legacy (pre-ADR-0159) report gets the generic summary. */
export const verificationSummary: ArtifactSummarizer = (props) => {
  const r = props.artifact.format === "json" ? asVerificationReport(props.value) : undefined;
  if (!r) return genericSummary(props);
  return (
    <Group gap={6} data-verification-summary>
      <Badge color={OUTCOME_COLOR[r.outcome] ?? "gray"} variant="light">
        {r.outcome}
      </Badge>
      <Text size="sm">{reportSummary(r)}</Text>
    </Group>
  );
};
