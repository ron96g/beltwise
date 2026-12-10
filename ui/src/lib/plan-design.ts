// What the Plan & Design tab shows (ADR-0190 §2), generically: the newest live artifact of each design type
// (`export.design`) produced before the first code-producing stage whose covering gate has a live approval made after
// it. The covering gate is the stage's own gate, else the first later gate reviewing the type, else the next later gate. Pure.

import type { ArtifactSummary, ItemDetail } from "./api";

type Input = Pick<ItemDetail, "workflow" | "artifacts" | "approvals" | "checks" | "runs" | "artifactTypes">;

/** firstCodeStage is the workflow index of the first stage with a CheckRun or a Unit run, or the stage count. */
export function firstCodeStage(detail: Input): number {
  const stages = detail.workflow?.stages ?? [];
  const code = new Set<string>([
    ...(detail.checks ?? []).map((c) => c.stage ?? ""),
    ...(detail.runs ?? []).filter((r) => r.unit).map((r) => r.stage),
  ]);
  const i = stages.findIndex((s) => code.has(s));
  return i < 0 ? stages.length : i;
}

/** planDesignArtifacts lists the approved plan and design, in workflow order. */
export function planDesignArtifacts(detail: Input): ArtifactSummary[] {
  const stages = detail.workflow?.stages ?? [];
  const types = detail.artifactTypes ?? {};
  const isDesign = (type: string) => types[type]?.exportDesign === true;
  const limit = firstCodeStage(detail);
  const gates = detail.workflow?.gates ?? [];
  const gateAt = (i: number) => gates.find((g) => g.stage === stages[i]);
  const coveringGate = (at: number, type: string): string | undefined => {
    if (gateAt(at)) return stages[at];
    let next: string | undefined;
    for (let i = at + 1; i < stages.length; i++) {
      const g = gateAt(i);
      if (!g) continue;
      if (g.reviews?.includes(type)) return g.stage;
      next ??= g.stage;
    }
    return next;
  };
  const approvals = (detail.approvals ?? []).filter(
    (a) => !a.superseded && a.phase !== "Superseded" && a.decision === "approve",
  );
  const approved = (a: ArtifactSummary, at: number) => {
    const gate = coveringGate(at, a.type);
    return gate !== undefined && approvals.some((p) => p.stage === gate && (p.createdAt ?? "") >= (a.createdAt ?? ""));
  };

  const newest = new Map<string, ArtifactSummary>();
  for (const a of detail.artifacts ?? []) {
    const at = stages.indexOf(a.stage);
    if (at < 0 || at >= limit || !isDesign(a.type) || !approved(a, at)) continue;
    const cur = newest.get(a.type);
    if (!cur || (a.createdAt ?? "") >= (cur.createdAt ?? "")) newest.set(a.type, a);
  }
  return [...newest.values()].sort((a, b) => stages.indexOf(a.stage) - stages.indexOf(b.stage));
}
