import { parseJSON } from "./artifact-view";
// The decision sheet's state across the item (ADR-0139 §1): which decisions are answered (by whom, when), which are
// open, the progress line, and whether a human can answer at all — an item planned before decision Clarifications
// existed has none, so the console offers a restart of the plan stage instead (no Clarification is created after the
// fact). Pure, so it is unit-testable.

import type { ArtifactSummary, ClarificationSummary, DecisionAnswerValue, DecisionQuestion, ItemDetail } from "./api";

export interface GivenAnswer extends DecisionAnswerValue {
  by?: string;
  at?: string;
}

/** givenAnswers is the latest live answer per decision id across the item's decision Clarifications. */
export function givenAnswers(clarifications: ClarificationSummary[]): Record<string, GivenAnswer> {
  const out: Record<string, GivenAnswer> = {};
  const live = clarifications
    .filter((c) => !c.superseded && (c.decisions?.length ?? 0) > 0)
    .sort((a, b) => (a.createdAt ?? "").localeCompare(b.createdAt ?? "") || a.name.localeCompare(b.name));
  for (const c of live) {
    for (const a of c.decisionAnswers ?? []) out[a.decisionId] = { ...a, by: c.answeredBy, at: c.createdAt };
  }
  return out;
}

/** progressLine: "2 of 4 decided · 2 required open". */
export function progressLine(decisions: DecisionQuestion[], answers: Record<string, GivenAnswer>, alreadyDecided = 0): string {
  const decided = alreadyDecided + decisions.filter((d) => answers[d.id]).length;
  const requiredOpen = decisions.filter((d) => d.required && !answers[d.id]).length;
  return `${decided} of ${alreadyDecided + decisions.length} decided · ${requiredOpen} required open`;
}

/** openDecisionClarification is the item's live, unanswered decisions Clarification of a stage, if any. */
export function openDecisionClarification(detail: ItemDetail, stage?: string): ClarificationSummary | undefined {
  return detail.clarifications.find(
    (c) =>
      (stage === undefined || c.stage === stage) &&
      !c.superseded &&
      (c.decisions?.length ?? 0) > 0 &&
      c.phase !== "Answered" &&
      !(c.decisionAnswers?.length ?? 0),
  );
}

/**
 * needsRestartToAnswer: the plan has required decisions nobody answered, no decisions Clarification exists for the item
 * (it was planned before ADR-0139), and the item has reached or passed the plan stage (or failed) — so the only way to
 * answer is to restart the plan stage.
 */
export function needsRestartToAnswer(detail: ItemDetail, planStage: string, decisions: DecisionQuestion[]): boolean {
  const answers = givenAnswers(detail.clarifications);
  if (!decisions.some((d) => d.required && !answers[d.id])) return false;
  if (detail.clarifications.some((c) => !c.superseded && (c.decisions?.length ?? 0) > 0)) return false;
  if (detail.item.phase === "Failed") return true;
  const stages = detail.workflow?.stages ?? [];
  const at = stages.indexOf(detail.item.stage);
  const plan = stages.indexOf(planStage);
  // At the plan stage itself the plan is being (re)produced, and the new plan's decisions will be asked; no hint then.
  return plan >= 0 && at > plan;
}

/** sheetArtifact is the newest artifact of the clarification's stage whose decisions include the sheet's ids. */
export function sheetArtifact(artifacts: ArtifactSummary[], clarification: ClarificationSummary): ArtifactSummary | undefined {
  const ids = new Set((clarification.decisions ?? []).map((d) => d.id));
  return artifacts
    .filter((a) => a.stage === clarification.stage && a.format === "json")
    .filter((a) => {
      const v = parseJSON(a.content) as { decisions?: { id?: string }[] } | null;
      return Array.isArray(v?.decisions) && v.decisions.some((d) => d?.id && ids.has(d.id));
    })
    .sort((a, b) => (b.createdAt ?? "").localeCompare(a.createdAt ?? ""))[0];
}

