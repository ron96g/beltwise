// The decision sheet's pure model (ADR-0139 §1): the initial form state (a non-required decision pre-selects its
// recommendation; a required one starts empty), validation and the answers payload. Pure, so it is unit-testable.

import type { DecisionAnswerValue, DecisionQuestion } from "./api";

export const OTHER = "other";

export interface DecisionDraft {
  choice: string;
  note: string;
}

export function initialDrafts(decisions: DecisionQuestion[]): Record<string, DecisionDraft> {
  return Object.fromEntries(
    decisions.map((d) => [d.id, { choice: !d.required && d.recommendation && d.options.includes(d.recommendation) ? d.recommendation : "", note: "" }]),
  );
}

/** decisionErrors lists, per decision, why the draft cannot be submitted (empty when it can). */
export function decisionErrors(decisions: DecisionQuestion[], drafts: Record<string, DecisionDraft>): Record<string, string> {
  const out: Record<string, string> = {};
  for (const d of decisions) {
    const draft = drafts[d.id] ?? { choice: "", note: "" };
    if (d.required && !draft.choice) out[d.id] = "This decision is required.";
    else if (draft.choice === OTHER && !draft.note.trim()) out[d.id] = "Say what you choose instead.";
  }
  return out;
}

/** answersPayload builds the route's answers: every decision with a choice (optional untouched ones are omitted). */
export function answersPayload(decisions: DecisionQuestion[], drafts: Record<string, DecisionDraft>): DecisionAnswerValue[] {
  const out: DecisionAnswerValue[] = [];
  for (const d of decisions) {
    const draft = drafts[d.id];
    if (!draft?.choice) continue;
    const answer: DecisionAnswerValue = { decisionId: d.id, choice: draft.choice };
    if (draft.note.trim()) answer.note = draft.note.trim();
    out.push(answer);
  }
  return out;
}

/**
 * displayOptions is the choices a decision card offers: the plan's options without any "other" (case-insensitive,
 * e.g. a plan echoing an earlier "other" answer) and without duplicates, then the console's own Other.
 */
export function displayOptions(options: readonly string[]): string[] {
  return [...new Set(options.filter((o) => o.trim().toLowerCase() !== OTHER)), OTHER];
}
