// Why a Blocked item is blocked and what a human does about it (ADR-0165 §2). Pure, so the wording is testable. The
// readable reason comes from the control plane (a failed publication's error starts with one readable line, written
// by the connector); the console only picks it and never mentions a clarification unless one is open.

import type { ClarificationSummary, ItemDetail, OutboxSummary } from "./api";

export interface BlockedState {
  cause: "clarification" | "publication" | "other";
  /** One readable line. */
  reason: string;
  /** The raw details (the full error), when they say more than the reason. */
  details?: string;
  /** What the human does next. */
  remedy: string;
}

const firstLine = (s: string) => (s.split("\n", 1)[0] ?? "").trim();

function openClarification(c: ClarificationSummary): boolean {
  return !c.superseded && c.phase !== "Answered" && (c.answers?.length ?? 0) === 0;
}

/**
 * failedPublication is the live publication that failed for good: the one the item's message names, else the first.
 * A message a restart superseded is history and never the reason.
 */
export function failedPublication(outbox: OutboxSummary[] | undefined, message = ""): OutboxSummary | undefined {
  const failed = (outbox ?? []).filter((m) => m.phase === "Failed" && !m.superseded);
  return failed.find((m) => message.includes(`publication ${m.name} `)) ?? failed[0];
}

/** blockedState explains a Blocked item; undefined for any other phase. */
export function blockedState(detail: Pick<ItemDetail, "item"> & Partial<Pick<ItemDetail, "clarifications" | "outbox">>): BlockedState | undefined {
  const { item } = detail;
  if (item.phase !== "Blocked") return undefined;
  if ((detail.clarifications ?? []).some((c) => openClarification(c) && c.stage === item.stage)) {
    return { cause: "clarification", reason: "The agents asked questions.", remedy: "Answer the open questions (see Action required)." };
  }
  const restart = `Fix the cause, then restart from “${item.stage}”.`;
  const failed = failedPublication(detail.outbox, item.message);
  if (failed) {
    const raw = failed.lastError || failed.message || "";
    const reason = firstLine(raw) || "The publication failed.";
    return { cause: "publication", reason: `Publication failed: ${reason}`, details: raw !== reason ? raw : undefined, remedy: restart };
  }
  const message = item.message ?? "";
  const reason = firstLine(message) || "The item is blocked.";
  return { cause: "other", reason, details: message !== reason ? message : undefined, remedy: "Restart it from the failing stage, or submit feedback to continue." };
}
