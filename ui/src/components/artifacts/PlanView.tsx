"use client";

// The implementation-plan renderer (ADR-0139 §1/§3): the summary, the decision sheet in the DecisionsView (read-only:
// open decisions are answered in Action required, ADR-0139 §4), the risks as a readable list and the rest of the plan through the schema-driven
// renderer — never the generic "Id / Options / Required: true" dump of the decisions.

import { List, Stack, Title } from "@mantine/core";

import type { ResolvedDecision, DecisionQuestion } from "../../lib/api";
import { buildView, type SchemaNode } from "../../lib/artifact-view";
import { DecisionsView } from "../DecisionsView";
import { MarkdownView } from "../Markdown";
import { GenericArtifact } from "./GenericArtifact";
import type { ArtifactRenderer } from "./registry";

/** riskItems turns the plan's risks into list items: Markdown bullets, else lines, else sentences split on ";". */
export function riskItems(risks: unknown): string[] {
  if (Array.isArray(risks)) return risks.map(String).filter((r) => r.trim());
  const text = typeof risks === "string" ? risks.trim() : "";
  if (!text) return [];
  const bullets = text.split("\n").map((l) => l.replace(/^\s*[-*\d.)]+\s+/, "").trim()).filter(Boolean);
  if (bullets.length > 1) return bullets;
  return text.split(/;\s+/).map((r) => r.trim()).filter(Boolean);
}

export const PlanView: ArtifactRenderer = ({ artifact, value, schema }) => {
  const plan = (value && typeof value === "object" ? value : {}) as Record<string, unknown>;
  const decisions = (Array.isArray(plan.decisions) ? plan.decisions : []) as DecisionQuestion[];
  const resolved = (Array.isArray(plan.resolved) ? plan.resolved : []) as ResolvedDecision[];
  const { summary, risks, decisions: _d, resolved: _r, ...rest } = plan;
  const restSchema: SchemaNode | undefined = schema ? { ...schema, properties: { ...(schema.properties ?? {}) } } : undefined;
  if (restSchema?.properties) {
    delete restSchema.properties.summary;
    delete restSchema.properties.risks;
    delete restSchema.properties.decisions;
    delete restSchema.properties.resolved;
  }
  const risksList = riskItems(risks);
  return (
    <Stack gap="md" data-plan-view>
      {typeof summary === "string" && summary.trim() ? <MarkdownView>{summary}</MarkdownView> : null}
      {decisions.length || resolved.length ? <DecisionsView decisions={decisions} resolved={resolved} stage={artifact.stage} /> : null}
      {risksList.length ? (
        <div data-plan-risks>
          <Title order={6}>Risks</Title>
          <List size="sm">
            {risksList.map((r, i) => (
              <List.Item key={i}>
                <MarkdownView>{r}</MarkdownView>
              </List.Item>
            ))}
          </List>
        </div>
      ) : null}
      {Object.keys(rest).length ? <GenericArtifact node={buildView(rest, restSchema)} /> : null}
    </Stack>
  );
};
