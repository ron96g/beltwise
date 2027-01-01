"use client";

// The item-detail panels (M20, ADR-0112 §3): a capability-gated panel layout like v1's `item-panels.tsx`. Each panel
// reads the read-only UI API's projection and renders one facet of the item — planning, verification, the checks with
// their evidence, the Units ledger and the item metrics. The registry (`lib/panels.ts`) decides which are shown.

import { Badge, Group, Progress, SimpleGrid, Stack, Table, Text, ThemeIcon } from "@mantine/core";
import { IconChartBar, IconChecklist, IconStack2, IconZoomCheck } from "@tabler/icons-react";
import { Button } from "@mantine/core";
import { createContext, useContext, useState, type ReactNode } from "react";

import type { ArtifactSummary, CheckRunSummary, ItemDetail, UnitSummary } from "../lib/api";
import { ChangeBadge } from "./ChangeSummary";
import { RetryButton } from "./RetryButton";
import { ScopeChip } from "./ScopeChip";
import { attemptLabel } from "../lib/now";
import { groupAttempts, stripSandboxHeader, type AttemptGroup } from "../lib/attempts";
import { itemPanels, type PanelDef } from "../lib/panels";
import { resultTone } from "../lib/view";
import { Badge as ToneBadge } from "./Badge";
import "./artifacts";
import { StructuredArtifact } from "./artifacts/StructuredArtifact";
import { FoldCard } from "./FoldCard";
import { ArtifactPreview } from "./ArtifactPreview";
import { SelectionLayer } from "./SelectionLayer";
import { MarkdownView } from "./Markdown";

/** PanelItem carries the item name to each panel's fold state (ADR-0133 §5). */
const PanelItem = createContext<string | undefined>(undefined);

/** ItemPanels renders the capability-gated panels for an item, in region/order (ADR-0112 §3). */
export function ItemPanels({ detail, only }: { detail: ItemDetail; only?: string[] }) {
  const panels = itemPanels(detail).filter((p) => !only || only.includes(p.id));
  if (panels.length === 0) {
    return null;
  }
  return (
    <Stack gap="md" mt="md">
      {panels.map((panel) => (
        <div key={panel.id} data-panel={panel.id}>
          <PanelItem.Provider value={detail.item.name}>{renderPanel(panel, detail)}</PanelItem.Provider>
        </div>
      ))}
    </Stack>
  );
}

function renderPanel(panel: PanelDef, detail: ItemDetail): ReactNode {
  switch (panel.id) {
    case "verification":
      return <VerificationPanel detail={detail} />;
    case "checks":
      return <ChecksPanel detail={detail} />;
    case "unit-progress":
      return <UnitProgressPanel detail={detail} />;
    case "item-metrics":
      return <ItemMetricsPanel detail={detail} />;
    default:
      return null;
  }
}

/** PanelShell is a titled card with an icon and a count/status badge — the shared surface every panel uses. */
function PanelShell({
  icon,
  title,
  right,
  children,
  defaultOpen = true,
  summary,
  summaryOnlyFolded,
}: {
  icon: ReactNode;
  title: string;
  right?: ReactNode;
  children: ReactNode;
  defaultOpen?: boolean;
  summary?: ReactNode;
  summaryOnlyFolded?: boolean;
}) {
  const item = useContext(PanelItem);
  return (
    <FoldCard
      item={item}
      card={`panel-${title.toLowerCase().replace(/[^a-z0-9]+/g, "-")}`}
      label={title}
      header={
        <Group gap={8} wrap="nowrap">
          <ThemeIcon variant="light" color="cyan" size="md" radius="sm">
            {icon}
          </ThemeIcon>
          <Text fw={600}>{title}</Text>
        </Group>
      }
      right={right}
      defaultOpen={defaultOpen}
      summary={summary}
      summaryOnlyFolded={summaryOnlyFolded}
    >
      {children}
    </FoldCard>
  );
}

/** ArtifactCard renders one artifact's body (Markdown as prose, a structured format as a fenced code block). */
export function ArtifactCard({ artifact }: { artifact: ArtifactSummary }) {
  return (
    <Stack gap={4}>
      <Group gap="xs">
        <Text size="xs" c="dimmed" ff="monospace">
          {artifact.type} · {artifact.format}
        </Text>
      </Group>
      <ArtifactBody artifact={artifact} />
    </Stack>
  );
}

/**
 * ArtifactBody renders an artifact human-readably (ADR-0137): Markdown as prose; a JSON artifact through its registered
 * renderer, else the schema-driven generic renderer — never raw JSON by default, with a collapsed "Raw JSON" toggle for
 * debugging; anything unparseable (or YAML) as a code block.
 */
export function ArtifactBody({ artifact, preview = true }: { artifact: ArtifactSummary; preview?: boolean }) {
  // Every rendered artifact is selectable for feedback or a question (ADR-0140 §1), and a long one is a preview with
  // "Read full" instead of an inner scroll area (ADR-0209 §1).
  const body = (
    <SelectionLayer artifact={artifact}>
      <StructuredArtifact artifact={artifact} />
    </SelectionLayer>
  );
  return preview ? <ArtifactPreview label={artifact.type}>{body}</ArtifactPreview> : body;
}

/** verificationArtifactTypes are the artifact types the verification panel shows. */
const VERIFICATION_ARTIFACT_TYPES = ["verification-report", "verification-plan", "test-results", "unit-result"];

/** VerificationPanel shows the newest verification artifacts, earlier attempts folded (ADR-0103, ADR-0190 §3). */
function VerificationPanel({ detail }: { detail: ItemDetail }) {
  const artifacts = orderedArtifacts(detail, VERIFICATION_ARTIFACT_TYPES);
  const groups = groupAttempts(artifacts, (a) => `${a.type}/${a.producedBy?.name ?? a.name}`);
  return (
    <PanelShell
      icon={<IconZoomCheck size={16} />}
      title="Verification"
      right={<Badge variant="light" color="gray">{groups.length} reports</Badge>}
    >
      {groups.length === 0 ? (
        <Text size="sm" c="dimmed" fs="italic">
          Nothing has been verified yet.
        </Text>
      ) : (
        <Stack gap="lg">
          {groups.map((g) => (
            <div key={g.base} data-verification-group={g.base}>
              <ArtifactCard artifact={g.newest} />
              <EarlierAttempts group={g} render={(a) => <ArtifactCard key={a.name} artifact={a} />} />
            </div>
          ))}
        </Stack>
      )}
    </PanelShell>
  );
}

/** EarlierAttempts is a group's "N earlier attempts" toggle revealing the history (ADR-0190 §3). */
function EarlierAttempts<T>({ group, render }: { group: AttemptGroup<T>; render: (item: T) => ReactNode }) {
  const [open, setOpen] = useState(false);
  const n = group.earlier.length;
  if (n === 0) return null;
  return (
    <div data-earlier-attempts={group.base}>
      <Button variant="subtle" size="compact-xs" color="gray" onClick={() => setOpen((o) => !o)} aria-expanded={open}>
        {open ? "Hide" : "Show"} {n} earlier attempt{n === 1 ? "" : "s"}
      </Button>
      {open ? <Stack gap="xs" mt={4} style={{ opacity: 0.75 }}>{group.earlier.map(render)}</Stack> : null}
    </div>
  );
}

/** ChecksPanel shows each check's newest attempt and its evidence, earlier attempts folded (ADR-0103 §4, ADR-0190 §3). */
function ChecksPanel({ detail }: { detail: ItemDetail }) {
  const checks = detail.checks ?? [];
  const groups = groupAttempts(checks, (c) => c.name);
  return (
    <PanelShell
      icon={<IconChecklist size={16} />}
      title="Check evidence"
      right={<Badge variant="light" color="gray">{groups.length}</Badge>}
    >
      {checks.length === 0 ? (
        <Text size="sm" c="dimmed" fs="italic">
          No checks have run yet.
        </Text>
      ) : (
        <CheckTable groups={groups} />
      )}
    </PanelShell>
  );
}

/** CheckTable renders each check's newest attempt with its result, stage, commit and evidence; earlier ones on demand. */
function CheckTable({ groups }: { groups: AttemptGroup<CheckRunSummary>[] }) {
  return (
    <Table verticalSpacing="xs" fz="sm">
      <Table.Thead>
        <Table.Tr>
          <Table.Th>Check</Table.Th>
          <Table.Th>Result</Table.Th>
          <Table.Th>Stage</Table.Th>
          <Table.Th>Commit</Table.Th>
          <Table.Th>Evidence</Table.Th>
        </Table.Tr>
      </Table.Thead>
      <Table.Tbody>
        {groups.map((g) => (
          <CheckGroupRows key={g.base} group={g} />
        ))}
      </Table.Tbody>
    </Table>
  );
}

function CheckGroupRows({ group }: { group: AttemptGroup<CheckRunSummary> }) {
  const [open, setOpen] = useState(false);
  const n = group.earlier.length;
  return (
    <>
      <CheckRow check={group.newest}>
        {n > 0 ? (
          <Button variant="subtle" size="compact-xs" color="gray" onClick={() => setOpen((o) => !o)} aria-expanded={open} data-earlier-attempts={group.base}>
            {open ? "Hide" : "Show"} {n} earlier attempt{n === 1 ? "" : "s"}
          </Button>
        ) : null}
      </CheckRow>
      {open ? group.earlier.map((c) => <CheckRow key={c.name} check={c} earlier />) : null}
    </>
  );
}

function CheckRow({ check, earlier, children }: { check: CheckRunSummary; earlier?: boolean; children?: ReactNode }) {
  return (
    <Table.Tr data-check-row={check.name} data-earlier={earlier ? "" : undefined} style={earlier ? { opacity: 0.7 } : undefined}>
      <Table.Td>
        <Text size="sm" fw={600}>
          {check.check}
        </Text>
        <ScopeChip scope={check.scope} />
        {children}
      </Table.Td>
      <Table.Td style={{ whiteSpace: "nowrap" }}>
        {check.result ? (
          <ToneBadge label={check.result} tone={resultTone(check.result)} />
        ) : (
          <Text size="sm" c="dimmed">
            pending
          </Text>
        )}
      </Table.Td>
      <Table.Td>
        <Text size="xs" c="dimmed">
          {check.stage || "—"}
        </Text>
      </Table.Td>
      <Table.Td>
        <Text size="xs" ff="monospace">
          {check.commit ? check.commit.slice(0, 8) : "—"}
        </Text>
      </Table.Td>
      <Table.Td>
        <Text size="xs" ff="monospace" lineClamp={2} style={{ whiteSpace: "pre-wrap" }} data-check-evidence>
          {stripSandboxHeader(check.log ?? "") || check.message || "—"}
        </Text>
      </Table.Td>
    </Table.Tr>
  );
}

/** UNIT_STATE_COLOR is the Mantine colour of each Unit state (mirrors v1's unit-progress). */
const UNIT_STATE_COLOR: Record<string, string> = {
  pending: "gray",
  implementing: "cyan",
  checking: "violet",
  ready: "lime",
  blocked: "red",
};

/** UnitProgressPanel shows the item's Units ledger: each Unit, its state and its readiness checks (ADR-0114). */
function UnitProgressPanel({ detail }: { detail: ItemDetail }) {
  const units = detail.units;
  if (!units?.enabled) {
    return null;
  }
  const pct = units.total > 0 ? (units.ready / units.total) * 100 : 0;
  return (
    <PanelShell
      icon={<IconStack2 size={16} />}
      title="Units of work"
      right={
        <Text size="sm" c="dimmed">
          {units.ready} of {units.total} ready
        </Text>
      }
    >
      {units.error ? (
        <Text size="sm" c="red" mb="sm">
          {units.error}
        </Text>
      ) : null}
      {units.total > 0 ? <Progress value={pct} color={units.ready === units.total ? "lime" : "cyan"} mb="sm" /> : null}
      <Table verticalSpacing="xs" fz="sm">
        <Table.Thead>
          <Table.Tr>
            <Table.Th>Unit</Table.Th>
            <Table.Th>State</Table.Th>
            <Table.Th>Depends on</Table.Th>
            <Table.Th>Readiness checks</Table.Th>
          </Table.Tr>
        </Table.Thead>
        <Table.Tbody>
          {units.units.map((unit) => (
            <Table.Tr key={unit.id}>
              <Table.Td>
                <Text size="sm" fw={600}>
                  {unit.id}
                </Text>
                <Text size="xs" c="dimmed">
                  {unit.title}
                </Text>
                <ChangeBadge change={unit.change} />
              </Table.Td>
              <Table.Td>
                <Badge variant="light" color={UNIT_STATE_COLOR[unit.state] ?? "gray"}>
                  {unit.state}
                </Badge>
                {attemptLabel(unit) ? (
                  <Badge variant="outline" color={unit.failedCheck ? "orange" : "gray"} size="xs" data-attempt-chip={unit.id}>
                    {attemptLabel(unit)}
                  </Badge>
                ) : null}
                {unit.state !== "ready" && unit.state !== "pending" ? (
                  <RetryButton item={detail.item.name} unit={unit.id} />
                ) : null}
              </Table.Td>
              <Table.Td>
                <Text size="xs">{(unit.dependsOn ?? []).join(", ") || "—"}</Text>
              </Table.Td>
              <Table.Td>
                <Stack gap={2}>
                  {(unit.checks ?? []).map((check) => (
                    <Text key={check.id} size="xs">
                      {check.id}: {check.outcome || "not run"}
                    </Text>
                  ))}
                  {(unit.checks ?? []).length === 0 ? <Text size="xs" c="dimmed">—</Text> : null}
                </Stack>
              </Table.Td>
            </Table.Tr>
          ))}
        </Table.Tbody>
      </Table>
      {units.units.some((u) => (u.diagnostics ?? []).length > 0) ? (
        <Stack gap={2} mt="sm">
          {units.units.map((unit: UnitSummary) =>
            (unit.diagnostics ?? []).map((d) => (
              <Text key={`${unit.id}-${d}`} size="xs" c="dimmed">
                {unit.id}: {d}
              </Text>
            )),
          )}
        </Stack>
      ) : null}
    </PanelShell>
  );
}

/** ItemMetricsPanel shows a compact per-item metrics summary derived from the API (ADR-0082). */
function ItemMetricsPanel({ detail }: { detail: ItemDetail }) {
  const m = detail.metrics;
  if (!m) {
    return null;
  }
  return (
    <PanelShell
      icon={<IconChartBar size={16} />}
      title="Metrics"
      defaultOpen={false}
      summaryOnlyFolded
      summary={
        <Text size="xs" c="dimmed">
          {m.runs} runs · {m.succeeded} succeeded · {m.failed} failed · {m.artifacts} artifacts
        </Text>
      }
      right={<Badge variant="light" color="gray">{m.runs} runs</Badge>}
    >
      <SimpleGrid cols={{ base: 2, sm: 4 }}>
        <Stat label="Total runs" value={String(m.runs)} />
        <Stat label="Succeeded" value={String(m.succeeded)} />
        <Stat label="Failed" value={String(m.failed)} />
        <Stat label="Total checks" value={String(m.checks)} />
        <Stat label="Artifacts" value={String(m.artifacts)} />
        <Stat label="Stages" value={String(m.stages)} />
        <Stat label="Duration" value={duration(m.durationMs)} />
      </SimpleGrid>
    </PanelShell>
  );
}

function Stat({ label, value }: { label: string; value: string }) {
  return (
    <div>
      <Text size="xs" c="dimmed" tt="uppercase" fw={600}>
        {label}
      </Text>
      <Text fz={20} fw={700}>
        {value}
      </Text>
    </div>
  );
}

/** duration renders a millisecond span compactly, or an em dash when unknown. */
function duration(ms?: number): string {
  if (ms === undefined || ms <= 0) {
    return "—";
  }
  if (ms < 1000) {
    return `${ms} ms`;
  }
  if (ms < 60_000) {
    return `${(ms / 1000).toFixed(1)} s`;
  }
  return `${(ms / 60_000).toFixed(1)} m`;
}

/** orderedArtifacts returns the item's artifacts of the given types, most specific type first, newest within a type. */
function orderedArtifacts(detail: ItemDetail, types: string[]): ArtifactSummary[] {
  const artifacts = detail.artifacts ?? [];
  const out: ArtifactSummary[] = [];
  for (const type of types) {
    const ofType = artifacts
      .filter((a) => a.type === type)
      .sort((a, b) => (b.createdAt ?? "").localeCompare(a.createdAt ?? "") || a.name.localeCompare(b.name));
    out.push(...ofType);
  }
  return out;
}
