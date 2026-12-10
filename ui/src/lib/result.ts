// The item's result (ADR-0165 §1): once a human approved a review gate, the artifacts that gate covered are what the
// item produced, so they stay visible above the stages — while it publishes, when it is Done, and when it is Blocked
// after the gate. Data-driven from the workflow's gates (the same `reviews` the Action required panel shows), never a
// switch on workflow names. Pure, so it is testable without a browser.

import { reviewedArtifacts } from "./action";
import type { ArtifactSummary, GateSummary, ItemDetail, OutboxSummary } from "./api";

export interface ItemResult {
  /** The approved gate whose covered artifacts form the result. */
  gate: GateSummary;
  /** The covered artifacts, the gate's final one (the decision document, e.g. the review report) first. */
  artifacts: ArtifactSummary[];
}

/**
 * itemResult is the result of the item's furthest human gate a live approval approved, or undefined before any gate
 * passed (or for a workflow without a reviewed gate).
 */
export function itemResult(detail: Pick<ItemDetail, "workflow" | "approvals" | "artifacts">): ItemResult | undefined {
  const gates = detail.workflow?.gates ?? [];
  const stages = detail.workflow?.stages ?? [];
  const approved = new Set(
    detail.approvals.filter((a) => !a.superseded && a.phase !== "Superseded" && a.decision === "approve").map((a) => a.stage),
  );
  const passed = gates
    .filter((g) => approved.has(g.stage) && (g.reviews?.length ?? 0) > 0)
    .sort((a, b) => stages.indexOf(b.stage) - stages.indexOf(a.stage))[0];
  if (!passed) return undefined;
  const artifacts = reviewedArtifacts(detail.artifacts ?? [], [...(passed.reviews ?? [])].reverse());
  return artifacts.length ? { gate: passed, artifacts } : undefined;
}

/** Downgrade is how a connector posted a publication differently from what was asked, recorded on its result. */
export interface Downgrade {
  requestedEvent: string;
  postedEvent: string;
  reason: string;
}

/** downgradeOf reads a delivered publication's recorded downgrade (ADR-0165 §3). */
export function downgradeOf(m: OutboxSummary): Downgrade | undefined {
  const d = m.result?.factoryDowngrade as Downgrade | undefined;
  return d && typeof d === "object" && d.postedEvent ? d : undefined;
}

/** downgradeLabel says how a downgraded publication was posted. */
export function downgradeLabel(d: Downgrade): string {
  if (d.reason === "own-pull-request") return "posted as a comment (own pull request)";
  if (d.reason === "approval-refused") return "posted as a comment (approval refused)";
  return `posted as ${d.postedEvent.toLowerCase().replace(/_/g, " ").replace(/-/g, " ")}`;
}
