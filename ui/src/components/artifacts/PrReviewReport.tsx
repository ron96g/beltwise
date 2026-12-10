import { Badge, Button, Group, List, Stack, Text, Title } from "@mantine/core";
import { useContext } from "react";


import { type ThreadVerdict, verdictLabel } from "../../lib/followup";
import { MarkdownView } from "../Markdown";
import type { ArtifactRenderer } from "./registry";
import { openDiscussion } from "../DiscussionPanel";
import { ItemDetailContext } from "./context";

interface Finding {
  severity?: string;
  path?: string;
  line?: number;
  startLine?: number;
  side?: string;
  message?: string;
  suggestion?: string;
  /** The branch findings a fan-out judge merged into this one (ADR-0170 §4). */
  raisedBy?: BranchRef[];
}

export interface BranchRef {
  branch: string;
  findingId: string;
  family?: string;
}

export interface DroppedFinding extends BranchRef {
  reason: string;
}

interface Report {
  dropped?: DroppedFinding[];
  round?: string;
  threads?: ThreadVerdict[];
  verdict?: string;
  summary?: string;
  rationale?: string;
  accepted?: string[];
  requiredChanges?: string[];
  findings?: Finding[];
}

const VERDICT_COLOR: Record<string, string> = { accepted: "lime", "partially-accepted": "yellow", rejected: "red" };

const THREAD_COLOR: Record<string, string> = { addressed: "lime", "follow-up": "yellow", "hand-over": "grape" };

/** location renders a finding's place: `line` or `startLine-line`, with `(base)` for the old side (or the pre-v5 LEFT). */
export function location(f: Finding): string {
  if (!f.line) return "file";
  const range = f.startLine && f.startLine !== f.line ? `${f.startLine}-${f.line}` : `${f.line}`;
  return `line ${range}${f.side === "old" || f.side === "LEFT" ? " (base)" : ""}`;
}

/** PrReviewReportView renders a `pr-review-report` (ADR-0137 §1): the verdict, the reasoning and the findings by file. */
export const PrReviewReportView: ArtifactRenderer = ({ value }) => {
  const r = (value ?? {}) as Report;
  const detail = useContext(ItemDetailContext);
  const findings = r.findings ?? [];
  const byFile = new Map<string, Finding[]>();
  const general: Finding[] = [];
  for (const f of findings) {
    if (f.path) byFile.set(f.path, [...(byFile.get(f.path) ?? []), f]);
    else general.push(f);
  }
  return (
    <Stack gap="md" data-pr-review-report>
      <Group gap="xs">
        <Text fw={600}>Verdict</Text>
        <Badge size="lg" color={VERDICT_COLOR[r.verdict ?? ""] ?? "gray"} data-verdict>
          {r.verdict ?? "unknown"}
        </Badge>
        {detail ? (
          <Button size="compact-xs" variant="subtle" onClick={() => openDiscussion(detail.item.name)} data-discuss-report>
            Discuss this review
          </Button>
        ) : null}
        {r.round === "follow-up" ? (
          <Badge variant="light" data-round>
            follow-up round
          </Badge>
        ) : null}
      </Group>
      {r.round === "follow-up" ? (
        <Stack gap={6} data-thread-verdicts>
          <Title order={6}>Replies ({r.threads?.length ?? 0})</Title>
          {(r.threads ?? []).map((t) => (
            <Stack key={t.threadId} gap={2} data-thread={t.threadId}>
              <Group gap="xs">
                <Text ff="monospace" size="sm">
                  thread {t.threadId}
                </Text>
                <Badge size="sm" color={THREAD_COLOR[t.verdict] ?? "gray"}>
                  {verdictLabel(t.verdict)}
                </Badge>
              </Group>
              {t.body ? <MarkdownView>{t.body}</MarkdownView> : null}
            </Stack>
          ))}
          {findings.length ? null : (
            <Text size="sm" c="dimmed">
              No new findings — this round posts only its reactions and replies.
            </Text>
          )}
        </Stack>
      ) : null}
      {r.summary ? <MarkdownView>{r.summary}</MarkdownView> : null}
      {r.rationale ? (
        <div>
          <Title order={6}>Rationale</Title>
          <MarkdownView>{r.rationale}</MarkdownView>
        </div>
      ) : null}
      <Items title="Accepted" items={r.accepted} />
      <Items title="Required changes" items={r.requiredChanges} />
      {findings.length ? (
        <Stack gap="sm" data-findings>
          <Title order={6}>
            {r.round === "follow-up" ? "New findings" : "Findings"} ({findings.length})
          </Title>
          {[...byFile.entries()].map(([path, list]) => (
            <Stack key={path} gap={6} data-finding-file={path}>
              <Text ff="monospace" size="sm" fw={600}>
                {path}
              </Text>
              {list.map((f, i) => (
                <FindingView key={i} finding={f} />
              ))}
            </Stack>
          ))}
          {general.length ? (
            <Stack gap={6} data-general-findings>
              <Text size="sm" fw={600}>
                General
              </Text>
              {general.map((f, i) => (
                <FindingView key={i} finding={f} />
              ))}
            </Stack>
          ) : null}
        </Stack>
      ) : null}
      <DroppedList dropped={r.dropped} />
    </Stack>
  );
};

/** RaisedBy shows which specialist branches raised a judged finding (ADR-0170 §6). */
export function RaisedBy({ refs }: { refs?: BranchRef[] }) {
  if (!refs?.length) return null;
  return (
    <Group gap={4} data-raised-by>
      {refs.map((r) => (
        <Badge key={`${r.branch}/${r.findingId}`} size="xs" variant="outline" title={`${r.branch}/${r.findingId}`}>
          {r.branch}
          {r.family ? ` · ${r.family}` : ""}
        </Badge>
      ))}
    </Group>
  );
}

/** DroppedList is the folded list of branch findings a judge did not keep, with why (ADR-0170 §6). */
export function DroppedList({ dropped }: { dropped?: DroppedFinding[] }) {
  if (!dropped?.length) return null;
  return (
    <details data-dropped>
      <summary>
        <Text span size="sm" fw={600}>
          Dropped branch findings ({dropped.length})
        </Text>
      </summary>
        <List size="sm">
          {dropped.map((d) => (
            <List.Item key={`${d.branch}/${d.findingId}`}>
              <Text span ff="monospace" size="xs">
                {d.branch}/{d.findingId}
              </Text>{" "}
              — {d.reason}
            </List.Item>
          ))}
        </List>
    </details>
  );
}

function Items({ title, items }: { title: string; items?: string[] }) {
  if (!items?.length) return null;
  return (
    <div>
      <Title order={6}>{title}</Title>
      <List size="sm">
        {items.map((x, i) => (
          <List.Item key={i}>
            <MarkdownView>{x}</MarkdownView>
          </List.Item>
        ))}
      </List>
    </div>
  );
}

function FindingView({ finding }: { finding: Finding }) {
  return (
    <div style={{ borderLeft: "3px solid var(--mantine-color-default-border)", paddingLeft: 10 }} data-finding>
      <Group gap="xs">
        <Badge size="sm" color={finding.severity === "blocking" ? "red" : "gray"} variant="light">
          {finding.severity ?? "note"}
        </Badge>
        {finding.path ? (
          <Text size="xs" c="dimmed" ff="monospace">
            {location(finding)}
          </Text>
        ) : null}
        <RaisedBy refs={finding.raisedBy} />
      </Group>
      {finding.message ? <MarkdownView>{finding.message}</MarkdownView> : null}
      {finding.suggestion ? <MarkdownView>{"Suggested change:\n\n```\n" + finding.suggestion + "\n```"}</MarkdownView> : null}
    </div>
  );
}
