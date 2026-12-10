"use client";

// The retrospective-report renderer (ADR-0196, AC-RT1-8..11): a header (window, counts, summary), the action items as
// DecisionsView cards with a type-specific body (target, recommendation, problem, proposal, expected effect, cited
// evidence), the issues, what went well, and the measured effect of earlier action items. The body is also registered
// as the decision detail, so Action required answers the same cards.

import { Badge, Button, Card, Group, List, Stack, Text, ThemeIcon, Tooltip } from "@mantine/core";
import { IconCheck, IconChevronDown, IconChevronRight } from "@tabler/icons-react";
import Link from "next/link";
import { useState } from "react";

import { buildView } from "../../lib/artifact-view";
import {
  actionItems,
  asRetrospectiveReport,
  displayOf,
  effectSentence,
  evidenceCount,
  fewData,
  formatValue,
  gapText,
  goalText,
  groupEvidence,
  hasBaseline,
  headerCounts,
  sampleCaption,
  scaleMax,
  targetLabel,
  verdictSentence,
  VERDICT_COLOR,
  type ActionItem,
  type Effect,
  type PreviousEffect,
} from "../../lib/retrospective";
import { DecisionsView } from "../DecisionsView";
import { MarkdownView } from "../Markdown";
import { GenericArtifact } from "./GenericArtifact";
import type { ArtifactRenderer, ArtifactSummarizer, DecisionDetail } from "./registry";
import { genericSummary } from "./summaries";

/** EvidenceChips cites resources, collapsed behind a count; open, grouped by item with short labels. */
export function EvidenceChips({ names }: { names: string[] }) {
  const [open, setOpen] = useState(false);
  if (!names.length) return null;
  return (
    <Stack gap={4} data-evidence>
      <Button
        variant="subtle"
        size="compact-xs"
        color="gray"
        w="fit-content"
        onClick={() => setOpen((v) => !v)}
        aria-expanded={open}
        leftSection={open ? <IconChevronDown size={12} /> : <IconChevronRight size={12} />}
        data-evidence-toggle
      >
        {evidenceCount(names)}
      </Button>
      {open
        ? groupEvidence(names).map((g) => (
            <Group key={g.item} gap={4} data-evidence-group={g.item}>
              <Text size="xs" c="dimmed" ff="monospace">
                {g.item}
              </Text>
              {g.refs.map((r) => (
                <Tooltip key={r.name} label={r.name} withArrow>
                  {r.isRun ? (
                    <Badge
                      component={Link}
                      href={`/items/${encodeURIComponent(r.item)}?run=${encodeURIComponent(r.name)}`}
                      variant="light"
                      color="cyan"
                      size="sm"
                      style={{ cursor: "pointer", textTransform: "none" }}
                      data-evidence-chip={r.name}
                    >
                      {r.label}
                    </Badge>
                  ) : (
                    <Badge variant="outline" color="gray" size="sm" style={{ textTransform: "none" }} data-evidence-chip={r.name}>
                      {r.label}
                    </Badge>
                  )}
                </Tooltip>
              ))}
            </Group>
          ))
        : null}
    </Stack>
  );
}

/** Marker is one labelled point on the effect scale. */
function Marker({ at, label, color, kind, lane }: { at: number; label: string; color: string; kind: string; lane: 0 | 1 | 2 }) {
  // lane 0 labels above the track, lanes 1 and 2 below it, so "goal" and "after change" never overlap.
  const top = [0, 30, 46][lane];
  return (
    <div data-marker={kind} style={{ position: "absolute", left: `${at}%`, top: 0, bottom: 0 }}>
      <div style={{ position: "absolute", top: 14, height: 14, width: 2, marginLeft: -1, background: color }} />
      <Text
        size="xs"
        fw={600}
        c={color}
        style={{ position: "absolute", top, lineHeight: "14px", whiteSpace: "nowrap", transform: at > 60 ? "translateX(-100%)" : at < 5 ? undefined : "translateX(-50%)" }}
      >
        {label}
      </Text>
    </div>
  );
}

/**
 * EffectView states the expected effect in plain language, then a 0..max scale with "now", "goal" (and, for an earlier
 * action item, "after change") markers and the gap labelled; the whole is one accessible sentence.
 */
export function EffectView({ effect, after, verdict }: { effect: Effect; after?: { value: number; samples: number }; verdict?: string }) {
  const d = displayOf(effect);
  const base = hasBaseline(effect) ? effect.baseline! : undefined;
  const max = scaleMax([base?.value ?? 0, effect.target, after?.value ?? 0], d);
  const pos = (v: number) => Math.max(0, Math.min(100, (v / max) * 100));
  const few = fewData(effect);
  const sentence = [effectSentence(effect), sampleCaption(effect), verdict].filter(Boolean).join(". ");
  return (
    <Stack gap={6} data-effect>
      <Text size="sm" data-effect-sentence>
        <b>{d.label}</b>{" "}
        <Text span c="dimmed" size="sm">
          ({effect.scope.name})
        </Text>
        {" · "}
        {base ? (
          <>
            now <b data-effect-now>{formatValue(base.value, d)}</b>
          </>
        ) : (
          "no measurement yet"
        )}
        {" → goal "}
        <b data-effect-goal>{goalText(effect.target, d)}</b>
        <Text span c="dimmed" size="sm">
          {" · "}
          {d.direction === "higher" ? "higher" : "lower"} is better
        </Text>
        {few ? (
          <Tooltip
            multiline
            w={280}
            withArrow
            label={`Only ${effect.baseline?.samples ?? 0} ${d.sampleNoun} were measured (${effect.minSamples ?? 5} wanted): the baseline is uncertain, so a change may be noise.`}
          >
            <Badge ml={6} color="yellow" variant="light" size="sm" style={{ textTransform: "none" }} data-few-data>
              {few}
            </Badge>
          </Tooltip>
        ) : null}
      </Text>
      {base ? (
        <div role="img" aria-label={sentence} data-effect-scale style={{ position: "relative", height: after ? 62 : 46, margin: "4px 8px 0" }}>
          <div style={{ position: "absolute", left: 0, right: 0, top: 18, height: 6, borderRadius: 3, background: "var(--mantine-color-default-border)" }} />
          <div
            data-effect-gap
            style={{
              position: "absolute",
              top: 18,
              height: 6,
              left: `${Math.min(pos(base.value), pos(effect.target))}%`,
              width: `${Math.abs(pos(base.value) - pos(effect.target))}%`,
              background: "var(--mantine-color-orange-light)",
            }}
          />
          <Marker at={pos(base.value)} label={`now ${formatValue(base.value, d)}`} color="var(--mantine-color-orange-6)" kind="now" lane={0} />
          <Marker at={pos(effect.target)} label={`goal ${formatValue(effect.target, d)}`} color="var(--mantine-color-lime-6)" kind="goal" lane={1} />
          {after ? (
            <Marker at={pos(after.value)} label={`after change ${formatValue(after.value, d)}`} color="var(--mantine-color-cyan-6)" kind="after" lane={2} />
          ) : null}
        </div>
      ) : null}
      {base ? (
        <Group gap="sm" data-effect-legend>
          {[
            ["now", "orange"],
            ["goal", "lime"],
            ...(after ? [["after change", "cyan"]] : []),
          ].map(([label, color]) => (
            <Group key={label} gap={4}>
              <span style={{ width: 8, height: 8, borderRadius: 4, background: `var(--mantine-color-${color}-6)`, display: "inline-block" }} />
              <Text size="xs" c="dimmed">
                {label}
              </Text>
            </Group>
          ))}
        </Group>
      ) : null}
      <Group gap="md" justify="space-between">
        <Text size="xs" c="dimmed" data-effect-caption>
          {sampleCaption(effect)}
        </Text>
        {base ? (
          <Text size="xs" c="orange" data-effect-gap-label>
            {gapText(base.value, effect.target)}
          </Text>
        ) : null}
      </Group>
    </Stack>
  );
}

/** PreviousEffectView is an earlier accepted action item's measured effect with its verdict. */
function PreviousEffectView({ p }: { p: PreviousEffect }) {
  return (
    <Card withBorder padding="sm" data-previous={p.actionItem}>
      <Group gap="xs" mb={4}>
        <Text size="sm" ff="monospace">
          {p.retrospective ? `${p.retrospective} · ` : ""}
          {p.actionItem}
        </Text>
        <Badge color={VERDICT_COLOR[p.verdict] ?? "gray"} variant="light" data-verdict={p.verdict}>
          {p.verdict.replaceAll("-", " ")}
        </Badge>
        <Text size="sm" data-verdict-sentence>
          {verdictSentence(p)} · n={p.current.samples}
        </Text>
      </Group>
      {p.proposal ? (
        <Text size="xs" c="dimmed" lineClamp={2} mb={4}>
          {p.proposal}
        </Text>
      ) : null}
      <EffectView
        effect={{ metric: p.metric, display: p.display, scope: p.scope, target: p.target ?? 0, minSamples: p.minSamples, baseline: p.baseline }}
        after={p.current}
        verdict={verdictSentence(p)}
      />
    </Card>
  );
}

/** ActionItemBody is one action item's body inside its decision card. */
export function ActionItemBody({ item }: { item: ActionItem }) {
  return (
    <Stack gap="xs" data-action-item={item.id} style={{ minWidth: 0 }}>
      <Group gap={6}>
        {item.target ? (
          <Badge variant="outline" color="violet" style={{ textTransform: "none" }} data-target>
            {targetLabel(item.target)}
          </Badge>
        ) : null}
        {item.recommendation ? (
          <Badge variant="light" color={item.recommendation === "accept" ? "lime" : "red"} data-recommendation>
            recommends {item.recommendation}
          </Badge>
        ) : null}
      </Group>
      {item.problem ? (
        <Text size="sm" data-problem>
          {item.problem}
        </Text>
      ) : null}
      {item.proposal ? (
        <div data-proposal style={{ minWidth: 0, maxWidth: "100%", overflowX: "auto" }}>
          <Text size="xs" c="dimmed" fw={600} tt="uppercase">
            Proposal
          </Text>
          <MarkdownView>{item.proposal}</MarkdownView>
        </div>
      ) : null}
      {item.expectedEffect ? <EffectView effect={item.expectedEffect} /> : null}
      <EvidenceChips names={item.evidence ?? []} />
    </Stack>
  );
}

/** retrospectiveDecisionDetail is the action item's body for a decision id (registered, ADR-0137 §1). */
export const RetrospectiveDecisionDetail: DecisionDetail = ({ value, id }) => {
  const r = asRetrospectiveReport(value);
  const item = r ? actionItems(r).get(id) : undefined;
  return item ? <ActionItemBody item={item} /> : null;
};

export const RetrospectiveReportView: ArtifactRenderer = (props) => {
  const r = asRetrospectiveReport(props.value);
  if (!r) return <GenericArtifact node={buildView(props.value, props.schema)} />;
  const items = actionItems(r);
  return (
    <Stack gap="md" data-retrospective-report style={{ minWidth: 0, maxWidth: "100%" }}>
      <Stack gap={4} data-retro-header>
        <Group gap="xs">
          {r.window ? (
            <Badge variant="light" color="cyan" style={{ textTransform: "none" }} data-retro-window>
              {r.window}
            </Badge>
          ) : null}
          <Text size="sm" c="dimmed" data-retro-counts>
            {headerCounts(r)}
          </Text>
        </Group>
        <MarkdownView>{r.summary}</MarkdownView>
      </Stack>

      {items.size ? (
        <DecisionsView
          decisions={r.decisions.map((d) => ({ id: d.id, question: d.question ?? d.id, options: ["accept", "reject"], recommendation: d.recommendation, required: true }))}
          resolved={r.resolved.map((d) => ({ id: d.id, question: d.question ?? d.id, choice: d.choice ?? "", note: d.note, appliedIn: (d as { appliedIn?: string }).appliedIn ?? "" }))}
          detail={(id) => (items.get(id) ? <ActionItemBody item={items.get(id)!} /> : null)}
        />
      ) : (
        <Text size="sm" c="dimmed" data-no-action-items>
          No action items.
        </Text>
      )}

      {r.issues.length ? (
        <Stack gap="xs" data-retro-issues>
          <Text fw={600}>Issues</Text>
          {r.issues.map((i, n) => (
            <Card key={`${i.title}-${n}`} withBorder padding="sm" data-retro-issue>
              <Text fw={600} size="sm">
                {i.title}
              </Text>
              {i.detail ? (
                <Text size="sm" c="dimmed" mt={4}>
                  {i.detail}
                </Text>
              ) : null}
              <EvidenceChips names={i.evidence ?? []} />
            </Card>
          ))}
        </Stack>
      ) : null}

      {r.wentWell.length ? (
        <Stack gap="xs" data-retro-went-well>
          <Text fw={600}>Went well</Text>
          <List
            spacing={4}
            size="sm"
            icon={
              <ThemeIcon color="lime" size={18} radius="xl" variant="light">
                <IconCheck size={12} />
              </ThemeIcon>
            }
          >
            {r.wentWell.map((w) => (
              <List.Item key={w}>{w}</List.Item>
            ))}
          </List>
        </Stack>
      ) : null}

      {r.previousEffects.length ? (
        <Stack gap="xs" data-retro-previous>
          <Text fw={600}>Earlier action items</Text>
          {r.previousEffects.map((p) => (
            <PreviousEffectView key={`${p.retrospective}-${p.actionItem}`} p={p} />
          ))}
        </Stack>
      ) : null}
    </Stack>
  );
};

/** retrospectiveSummary is the stage card's one glance: the action items and their recommendations. */
export const retrospectiveSummary: ArtifactSummarizer = (props) => {
  const r = asRetrospectiveReport(props.value);
  if (!r) return genericSummary(props);
  const all = [...r.decisions, ...r.resolved];
  const accept = all.filter((d) => (d.choice ?? d.recommendation) === "accept").length;
  return (
    <Group gap={6} data-retro-summary>
      <Badge color="cyan" variant="light">
        {all.length} action item{all.length === 1 ? "" : "s"}
      </Badge>
      {all.length ? (
        <Badge color="lime" variant="light">
          {accept} accept
        </Badge>
      ) : null}
      <Text size="sm" c="dimmed">
        {r.issues.length} issue{r.issues.length === 1 ? "" : "s"}
        {r.window ? ` · ${r.window}` : ""}
      </Text>
    </Group>
  );
};
