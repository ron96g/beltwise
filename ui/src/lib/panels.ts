// The item-detail panel registry (ADR-0112 §1/§3, M20): a small, capability-gated registry like v1's `item-panels.tsx`.
// A panel is shown only when the item's workflow/status actually has the capability it requires, so the detail is not a
// wall of empty panels. Pure — no React — so the capability derivation and the selection are unit-testable.

import type { ArtifactSummary, ItemDetail } from "./api";

/** Where on the item page a panel goes, top to bottom (like v1's regions). */
export type PanelRegion = "attention" | "primary" | "operational";

/** A workflow-specific panel: shown only when the item has every capability in `requires` (ADR-0075 in v1). */
export interface PanelDef {
  id: string;
  title: string;
  region: PanelRegion;
  order: number;
  requires: string[];
}

/**
 * The console's core panels (M20), in order within each region. There is no Planning panel: the plan lives in the plan
 * stage card's tabs and open decisions are answered in Action required (ADR-0139 §4).
 */
export const ITEM_PANELS: PanelDef[] = [
  { id: "unit-progress", title: "Units of work", region: "attention", order: 10, requires: ["unit-execution"] },
  { id: "verification", title: "Verification", region: "operational", order: 10, requires: ["verification"] },
  { id: "checks", title: "Check evidence", region: "operational", order: 20, requires: ["checks"] },
  { id: "item-metrics", title: "Metrics", region: "operational", order: 30, requires: ["metrics"] },
];

/** The artifact types whose presence gives the item a planning capability. */
const PLANNING_TYPES = new Set(["signal", "implementation-plan", "plan", "units-of-work"]);
/** The artifact types whose presence gives the item a verification capability. */
const VERIFICATION_TYPES = new Set(["verification-plan", "verification-report", "test-results", "unit-result"]);
/** Stage names that read as a verification stage. */
const VERIFICATION_STAGES = /verif|review|check/i;

/**
 * itemCapabilities derives the item's capabilities from what the UI API returns: the artifact types it has produced,
 * the stages of its workflow, whether it has checks and whether its Units ledger is enabled. A panel renders only when
 * every capability it requires is present.
 */
export function itemCapabilities(detail: ItemDetail): Set<string> {
  const caps = new Set<string>();
  const artifacts = detail.artifacts ?? [];
  const types = new Set(artifacts.map((a) => a.type));
  const stages = detail.workflow?.stages ?? [];

  if ([...types].some((t) => PLANNING_TYPES.has(t)) || stages.some((s) => /plan/i.test(s))) {
    caps.add("planning");
  }
  if ([...types].some((t) => VERIFICATION_TYPES.has(t)) || stages.some((s) => VERIFICATION_STAGES.test(s))) {
    caps.add("verification");
  }
  if ((detail.checks?.length ?? 0) > 0) {
    caps.add("checks");
  }
  if (detail.units?.enabled) {
    caps.add("unit-execution");
  }
  if ((detail.runs?.length ?? 0) > 0 || artifacts.length > 0) {
    caps.add("metrics");
  }
  return caps;
}

/** The order panels appear in, by region: the main view first, then the attention items, then the operational ones. */
const REGION_ORDER: Record<PanelRegion, number> = { primary: 0, attention: 1, operational: 2 };

/** itemPanels returns the panels whose capabilities the item has, in region/order. */
export function itemPanels(detail: ItemDetail, panels: PanelDef[] = ITEM_PANELS): PanelDef[] {
  const caps = itemCapabilities(detail);
  return panels
    .filter((p) => p.requires.every((c) => caps.has(c)))
    .sort((a, b) => REGION_ORDER[a.region] - REGION_ORDER[b.region] || a.order - b.order);
}
/** An artifact grouped by the phase it belongs to, for the planning/verification panels. */
export function artifactsOfTypes(detail: ItemDetail, types: string[]): ArtifactSummary[] {
  const want = new Set(types);
  return (detail.artifacts ?? []).filter((a) => want.has(a.type));
}
