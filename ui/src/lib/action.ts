// The pure "action required" view model (ADR-0135 §1): what a human must do on an item now — decide an open Approval
// or answer an open Clarification — and, for an Approval, the gate's criteria, approvers, routes and the artifacts it
// covers. Pure, so it is unit-testable without a browser.

import type { ApprovalSummary, ArtifactSummary, ClarificationSummary, GateSummary, ItemDetail, ItemSummary } from "./api";

/** needsHuman reports whether an item waits for a human (an open gate or open questions). */
export function needsHuman(item: Pick<ItemSummary, "phase">): boolean {
  return item.phase === "AwaitingApproval" || item.phase === "Blocked";
}

/** countNeedsHuman counts the items waiting for a human. */
export function countNeedsHuman(items: Pick<ItemSummary, "phase">[]): number {
  return items.filter(needsHuman).length;
}

export type PendingAction =
  | { kind: "approval"; approval: ApprovalSummary; gate?: GateSummary; artifacts: ArtifactSummary[] }
  | { kind: "clarification"; clarification: ClarificationSummary };

/** isOpenApproval is a live, undecided approval. */
function isOpenApproval(a: ApprovalSummary): boolean {
  return !a.superseded && !a.decision && a.phase !== "Superseded";
}

/** isOpenClarification is a live clarification still missing answers. */
function isOpenClarification(c: ClarificationSummary): boolean {
  return !c.superseded && c.phase !== "Answered" && (c.answers?.length ?? 0) === 0;
}

/**
 * pendingActions lists what the human must do on the item: the open Approval of the item's current stage (with its gate
 * and the newest artifact of each type the gate covers), then any open Clarification of the current stage.
 */
export function pendingActions(detail: ItemDetail): PendingAction[] {
  const out: PendingAction[] = [];
  const stage = detail.item.stage;
  for (const approval of detail.approvals.filter(isOpenApproval)) {
    if (approval.stage !== stage) continue;
    const gate = detail.workflow?.gates?.find((g) => g.stage === approval.stage);
    out.push({ kind: "approval", approval, gate, artifacts: reviewedArtifacts(detail.artifacts ?? [], gate?.reviews ?? []) });
  }
  for (const clarification of detail.clarifications.filter(isOpenClarification)) {
    if (clarification.stage !== stage) continue;
    out.push({ kind: "clarification", clarification });
  }
  return out;
}

/** reviewedArtifacts picks the newest artifact of each reviewed type, in the gate's order. */
export function reviewedArtifacts(artifacts: ArtifactSummary[], types: string[]): ArtifactSummary[] {
  const out: ArtifactSummary[] = [];
  for (const type of types) {
    const newest = artifacts
      .filter((a) => a.type === type)
      .sort((a, b) => (b.createdAt ?? "").localeCompare(a.createdAt ?? "") || b.name.localeCompare(a.name))[0];
    if (newest) out.push(newest);
  }
  return out;
}

/** routeLabel says where a decision sends the item. */
export function routeLabel(next: string | undefined): string {
  return next ? `goes to “${next}”` : "ends the workflow";
}

/**
 * policyLines says, in plain words, what the approval policies decided on an approval (ADR-0180): auto-approved by a
 * policy, a dry-run policy that would have approved, or why each policy needs a human. Empty when the gate has none.
 */
export function policyLines(approval: ApprovalSummary): string[] {
  if (approval.decidedBy?.startsWith("policy:")) {
    const name = approval.decidedBy.slice("policy:".length);
    const signals = (approval.policy?.signals ?? []).map((s) => `${s.name}: ${s.result}`).join(", ");
    return [`auto-approved by policy ${name}${signals ? ` (${signals})` : ""}`];
  }
  if (!approval.policyRefs?.length) return [];
  if (!approval.policyEvaluated) {
    if (approval.decision) return [];
    return approval.policyWaiting
      ? [`policy waiting for checks — ${approval.policyWaiting}`]
      : [`approval policies ${approval.policyRefs.join(", ")} not evaluated yet`];
  }
  const out: string[] = [];
  if (approval.policy?.wouldApprove) out.push(`policy ${approval.policy.name} would have approved (dry-run)`);
  for (const p of approval.policies ?? []) {
    if (!p.passed) out.push(`policy ${p.name} needs a human: ${p.reason ?? "no reason recorded"}`);
  }
  return out;
}

/** actionArtifactNames are the artifacts the Action required panel renders in full, shown nowhere else in full (ADR-0190 §4). */
export function actionArtifactNames(detail: ItemDetail): Set<string> {
  const names = new Set<string>();
  for (const a of pendingActions(detail)) {
    if (a.kind === "approval") for (const x of a.artifacts) names.add(x.name);
  }
  return names;
}
