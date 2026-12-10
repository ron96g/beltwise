// The per-type stage-card summaries (ADR-0139 §3) and the generic fallback. A summary is one glance: badges, a line, a
// few counts — the full artifact stays behind "Show details".

import { Badge, Group, Text } from "@mantine/core";
import { parse as parseYAML } from "yaml";

import type { ArtifactSummary, ItemDetail } from "../../lib/api";
import { parseJSON } from "../../lib/artifact-view";
import type { ArtifactSummarizer } from "./registry";

type Obj = Record<string, unknown>;
const obj = (v: unknown): Obj => (v && typeof v === "object" && !Array.isArray(v) ? (v as Obj) : {});
const arr = (v: unknown): unknown[] => (Array.isArray(v) ? v : []);
const str = (v: unknown): string => (typeof v === "string" ? v : v === undefined || v === null ? "" : String(v));

/** firstParagraph is the first non-heading paragraph of Markdown, shortened. */
export function firstParagraph(md: string, max = 220): string {
  const para = md
    .split(/\n\s*\n/)
    .map((p) => p.trim())
    .find((p) => p && !p.startsWith("#") && !p.startsWith("```"));
  const text = (para ?? "")
    .split("\n")
    .map((l) => l.replace(/^\s*(?:[-*]|\d+[.)])\s+/, ""))
    .join("; ")
    .replace(/\s+/g, " ");
  return text.length > max ? `${text.slice(0, max - 1)}…` : text;
}

/** markdownSummary is a Markdown artifact's first heading and first paragraph, e.g. "AI plan review — Finding 1 …". */
export function markdownSummary(md: string): string {
  const heading = /^#{1,6}\s+(.+)$/m.exec(md)?.[1]?.trim();
  const para = firstParagraph(md, 160);
  return heading ? (para ? `${heading} — ${para}` : heading) : para;
}

/** parsedValue parses an artifact's content by its format (JSON or YAML); anything else is null. */
export function parsedValue(artifact: ArtifactSummary): unknown {
  if (artifact.format === "yaml") {
    try {
      return parseYAML(artifact.content);
    } catch {
      return null;
    }
  }
  return artifact.format === "markdown" ? null : parseJSON(artifact.content);
}

export const classificationSummary: ArtifactSummarizer = ({ value }) => {
  const v = obj(value);
  return (
    <Group gap={6}>
      {v.type ? <Badge color="cyan" variant="light">{str(v.type)}</Badge> : null}
      {v.priority ? <Badge color="orange" variant="light">{str(v.priority)}</Badge> : null}
      {arr(v.labels).slice(0, 4).map((l) => (
        <Badge key={str(l)} color="gray" variant="outline" size="sm">
          {str(l)}
        </Badge>
      ))}
    </Group>
  );
};

export const triageSummary: ArtifactSummarizer = ({ value }) => {
  const v = obj(value);
  const decision = str(v.outcome ?? v.decision);
  const reason = str(v.rationale ?? v.reason);
  return (
    <Group gap={6} wrap="nowrap" align="baseline">
      {decision ? <Badge color={decision === "accept" ? "lime" : "yellow"}>{decision}</Badge> : null}
      <Text size="sm" c="dimmed" lineClamp={2}>
        {reason}
      </Text>
    </Group>
  );
};

export const researchSummary: ArtifactSummarizer = ({ artifact }) => {
  const headings = (artifact.content.match(/^#{1,6}\s/gm) ?? []).length;
  const bullets = (artifact.content.match(/^\s*[-*]\s/gm) ?? []).length;
  return (
    <Text size="sm">
      {firstParagraph(artifact.content)}{" "}
      <Text span size="xs" c="dimmed">
        ({headings} sections, {bullets} points)
      </Text>
    </Text>
  );
};

/** decisionCounts counts a plan's decisions and how many a human has answered. */
export function decisionCounts(value: unknown, detail: ItemDetail): { total: number; required: number; answered: number } {
  const decisions = arr(obj(value).decisions).map(obj);
  const answered = new Set(detail.clarifications.flatMap((c) => (c.decisionAnswers ?? []).map((a) => a.decisionId)));
  return {
    total: decisions.length,
    required: decisions.filter((d) => d.required === true).length,
    answered: decisions.filter((d) => answered.has(str(d.id))).length,
  };
}

export const planSummary: ArtifactSummarizer = ({ value, detail }) => {
  const c = decisionCounts(value, detail);
  const units = arr(obj(parsedOf(detail, "units-of-work")).units);
  const criteria = new Set(units.flatMap((u) => arr(obj(u).criteria).map(str)));
  return (
    <Group gap={6}>
      <Badge color={c.answered < c.total ? "orange" : "lime"} variant="light" data-summary-decisions>
        decisions: {c.total - c.answered} open / {c.answered} answered
      </Badge>
      <Badge color="cyan" variant="light">{units.length} units</Badge>
      {criteria.size > 0 ? <Badge color="gray" variant="light">{criteria.size} criteria</Badge> : null}
    </Group>
  );
};

export const unitsSummary: ArtifactSummarizer = ({ value }) => {
  const units = arr(obj(value).units);
  const criteria = new Set(units.flatMap((u) => arr(obj(u).criteria).map(str)));
  const obligations = units.reduce<number>((n, u) => n + arr(obj(u).obligations).length, 0);
  return (
    <Text size="sm">
      {units.length} units{criteria.size > 0 ? ` · ${criteria.size} criteria` : ""} · {obligations} obligations
    </Text>
  );
};

/** genericSummary: a JSON/YAML artifact's title or first text field; Markdown's first paragraph. */
export const genericSummary: ArtifactSummarizer = ({ artifact, value }) => {
  if (value === null || value === undefined) {
    return (
      <Text size="sm" lineClamp={2}>
        {markdownSummary(artifact.content)}
      </Text>
    );
  }
  const v = obj(value);
  const key = ["title", "summary", "goal", "outcome", "verdict"].find((k) => typeof v[k] === "string") ??
    Object.keys(v).find((k) => typeof v[k] === "string");
  return (
    <Text size="sm" lineClamp={2}>
      {key ? str(v[key]) : `${Object.keys(v).length} fields`}
    </Text>
  );
};

/** parsedOf is the newest live artifact of a type, parsed. */
export function parsedOf(detail: ItemDetail, type: string): unknown {
  const a = (detail.artifacts ?? [])
    .filter((x) => x.type === type)
    .sort((x, y) => (y.createdAt ?? "").localeCompare(x.createdAt ?? ""))[0];
  return a ? parsedValue(a) : null;
}
