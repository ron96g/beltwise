// The artifact renderer registry (ADR-0137 §1, AGENTS.md rule 4): a dedicated renderer is registered per ArtifactType
// name; every other structured artifact falls back to the schema-driven generic renderer. Core code never switches on
// a type name — it looks the renderer up here.

import type { ReactNode } from "react";

import type { ArtifactSummary, ItemDetail } from "../../lib/api";
import type { SchemaNode } from "../../lib/artifact-view";

/** A renderer draws one parsed JSON artifact. */
export type ArtifactRenderer = (props: { artifact: ArtifactSummary; value: unknown; schema?: SchemaNode }) => ReactNode;

const renderers = new Map<string, ArtifactRenderer>();

/** registerArtifactRenderer registers the renderer for an ArtifactType name. */
export function registerArtifactRenderer(type: string, renderer: ArtifactRenderer): void {
  renderers.set(type, renderer);
}

/** artifactRenderer returns the renderer registered for a type, if any. */
export function artifactRenderer(type: string): ArtifactRenderer | undefined {
  return renderers.get(type);
}

/** A summarizer draws a one-glance summary of an artifact for a stage card (ADR-0139 §3). */
export type ArtifactSummarizer = (props: { artifact: ArtifactSummary; value: unknown; detail: ItemDetail }) => ReactNode;

/** A stage view draws a stage's artifacts together (e.g. a plan's tabs), keyed by the artifact type that marks it. */
export type StageView = (props: { stage: string; artifacts: ArtifactSummary[]; detail: ItemDetail }) => ReactNode;

const summarizers = new Map<string, ArtifactSummarizer>();
const stageViews = new Map<string, StageView>();

export function registerArtifactSummary(type: string, summarizer: ArtifactSummarizer): void {
  summarizers.set(type, summarizer);
}

export function artifactSummarizer(type: string): ArtifactSummarizer | undefined {
  return summarizers.get(type);
}

export function registerStageView(type: string, view: StageView): void {
  stageViews.set(type, view);
}

/** stageView returns the view registered for any of the stage's artifact types, if one is. */
export function stageView(types: string[]): StageView | undefined {
  for (const t of types) {
    const v = stageViews.get(t);
    if (v) return v;
  }
  return undefined;
}

/**
 * A decision detail draws the type-specific body of one decision of an artifact's decision sheet (e.g. a
 * retrospective's action item, ADR-0196), inside the DecisionsView's card, read-only or while answering.
 */
export type DecisionDetail = (props: { value: unknown; id: string }) => ReactNode;

const decisionDetails = new Map<string, DecisionDetail>();

export function registerDecisionDetail(type: string, detail: DecisionDetail): void {
  decisionDetails.set(type, detail);
}

export function decisionDetail(type: string): DecisionDetail | undefined {
  return decisionDetails.get(type);
}
