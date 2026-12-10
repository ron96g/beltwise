"use client";

// The plan stage's tabs (ADR-0139 §3): Decisions | Spec | Units | Validation plan — the plan read as a document.

import { Stack, Table, Tabs, Text } from "@mantine/core";
import type { ReactNode } from "react";

import type { ArtifactSummary, ItemDetail } from "../../lib/api";
import { DecisionsTabContext } from "../DecisionsView";
import { MarkdownView } from "../Markdown";
import { SelectionLayer } from "../SelectionLayer";
import { StructuredArtifact } from "./StructuredArtifact";
import { parsedOf, parsedValue } from "./summaries";
import type { StageView } from "./registry";

type Obj = Record<string, unknown>;
const obj = (v: unknown): Obj => (v && typeof v === "object" && !Array.isArray(v) ? (v as Obj) : {});
const arr = (v: unknown): unknown[] => (Array.isArray(v) ? v : []);
const str = (v: unknown): string => (typeof v === "string" ? v : v === undefined || v === null ? "" : String(v));

function newest(artifacts: ArtifactSummary[], type: string): ArtifactSummary | undefined {
  return artifacts.filter((a) => a.type === type).sort((a, b) => (b.createdAt ?? "").localeCompare(a.createdAt ?? ""))[0];
}

export const PlanTabs: StageView = ({ stage, artifacts, detail }) => {
  const plan = newest(artifacts, "implementation-plan");
  const spec = newest(artifacts, "spec");
  const validation = newest(artifacts, "validation-plan");
  const units = newest(artifacts, "units-of-work");
  // Every tab is selectable for feedback or a question about its own artifact (ADR-0140 §1).
  const selectable = (a: ArtifactSummary | undefined, node: ReactNode) =>
    a ? <SelectionLayer artifact={a}>{node}</SelectionLayer> : node;
  return (
    <Tabs defaultValue="decisions" data-plan-tabs>
      <Tabs.List>
        <Tabs.Tab value="decisions">Decisions</Tabs.Tab>
        <Tabs.Tab value="spec">Spec</Tabs.Tab>
        <Tabs.Tab value="units">Units</Tabs.Tab>
        <Tabs.Tab value="validation">Validation plan</Tabs.Tab>
      </Tabs.List>
      <Tabs.Panel value="decisions" pt="sm">
        {selectable(plan, <DecisionsTab stage={stage} plan={plan} detail={detail} />)}
      </Tabs.Panel>
      <Tabs.Panel value="spec" pt="sm">
        {spec ? selectable(spec, <StructuredArtifact artifact={spec} />) : <Empty what="spec" />}
      </Tabs.Panel>
      <Tabs.Panel value="units" pt="sm">
        {selectable(units, <UnitsTab detail={detail} />)}
      </Tabs.Panel>
      <Tabs.Panel value="validation" pt="sm">
        {validation ? selectable(validation, <ValidationTab value={parsedValue(validation)} />) : <Empty what="validation plan" />}
      </Tabs.Panel>
    </Tabs>
  );
};

function Empty({ what }: { what: string }) {
  return (
    <Text size="sm" c="dimmed" fs="italic">
      No {what} yet.
    </Text>
  );
}

function DecisionsTab({ plan }: { stage: string; plan?: ArtifactSummary; detail: ItemDetail }) {
  // The plan itself (decisions, risks, the rest) in its dedicated renderer: answerable when its Clarification is open.
  return (
    <DecisionsTabContext.Provider value={true}>
      <div data-decisions-tab>{plan ? <StructuredArtifact artifact={plan} /> : <Empty what="plan" />}</div>
    </DecisionsTabContext.Provider>
  );
}

function UnitsTab({ detail }: { detail: ItemDetail }) {
  const units = arr(obj(parsedOf(detail, "units-of-work")).units).map(obj);
  if (!units.length) return <Empty what="units" />;
  return (
    <Table withTableBorder striped data-units-table>
      <Table.Thead>
        <Table.Tr>
          <Table.Th>Unit</Table.Th>
          <Table.Th>Title</Table.Th>
          <Table.Th>Depends on</Table.Th>
          <Table.Th>Criteria</Table.Th>
          <Table.Th>Obligations</Table.Th>
        </Table.Tr>
      </Table.Thead>
      <Table.Tbody>
        {units.map((u) => (
          <Table.Tr key={str(u.id)}>
            <Table.Td ff="monospace">{str(u.id)}</Table.Td>
            <Table.Td>{str(u.title)}</Table.Td>
            <Table.Td>{arr(u.dependsOn).map(str).join(", ") || "—"}</Table.Td>
            <Table.Td>{arr(u.criteria).map(str).join(", ") || "—"}</Table.Td>
            <Table.Td>
              {arr(u.obligations)
                .map(obj)
                .map((o) => `${str(o.id)}: ${str(o.description)}`)
                .join("; ")}
            </Table.Td>
          </Table.Tr>
        ))}
      </Table.Tbody>
    </Table>
  );
}

function ValidationTab({ value }: { value: unknown }) {
  const v = obj(value);
  const criteria = arr(v.criteria).map(obj);
  const reviews = arr(v.manualReview).map(obj);
  // The skill's shape is criteria[{id, description, checks}] + manualReview[{id, focus}]; older plans wrote
  // criteria[{criterion, checks, manual}] + manualReview[{reviewFocus, review}]. Both read the same here.
  const reviewText = (ref: string) => {
    const r = reviews.find((x) => [x.id, x.review, x.reviewFocus].map(str).includes(ref));
    if (!r) return ref;
    return str(r.focus) || [r.review, r.reviewFocus].map(str).find((t) => t && t !== ref) || ref;
  };
  const described = criteria.some((c) => str(c.description));
  const prerequisites = arr(v.prerequisites ?? v.preflight).map(str);
  const prerequisitesLabel = v.prerequisites !== undefined ? "Prerequisites" : "Preflight";
  return (
    <Stack gap="sm">
      {criteria.length ? (
        <Table withTableBorder striped data-validation-table>
          <Table.Thead>
            <Table.Tr>
              <Table.Th>Criterion</Table.Th>
              {described ? <Table.Th>Description</Table.Th> : null}
              <Table.Th>Checks</Table.Th>
              <Table.Th>Manual review</Table.Th>
            </Table.Tr>
          </Table.Thead>
          <Table.Tbody>
            {criteria.map((c, i) => {
              const id = str(c.criterion ?? c.id);
              return (
                <Table.Tr key={`${id}-${i}`}>
                  <Table.Td ff="monospace">{id || "—"}</Table.Td>
                  {described ? (
                    <Table.Td>
                      <MarkdownView>{str(c.description)}</MarkdownView>
                    </Table.Td>
                  ) : null}
                  <Table.Td ff="monospace">{arr(c.checks).map(str).join(", ") || "—"}</Table.Td>
                  <Table.Td>
                    {c.manual && typeof c.manual !== "boolean" ? <MarkdownView>{reviewText(str(c.manual))}</MarkdownView> : c.manual ? "yes" : "—"}
                  </Table.Td>
                </Table.Tr>
              );
            })}
          </Table.Tbody>
        </Table>
      ) : null}
      {prerequisites.length ? (
        <Text size="sm">
          {prerequisitesLabel}: <Text span ff="monospace">{prerequisites.join(", ")}</Text>
        </Text>
      ) : null}
    </Stack>
  );
}
