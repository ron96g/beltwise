// Pure view-model helpers (ADR-0105 §2). They take API data in and return presentation-ready values: no Next, no
// React, no fetching, so they are testable without a browser.

import type { CheckSummary, ItemSummary, Transcript, TranscriptEntry } from "./api";

/** A visual tone the components map to a CSS class. */
export type Tone = "neutral" | "info" | "success" | "warning" | "danger";

/** phaseTone maps any lifecycle phase (item, run, check, workspace, approval, outbox) to a visual tone. */
export function phaseTone(phase: string): Tone {
  switch (phase) {
    case "Done":
    case "Succeeded":
    case "Approved":
    case "Ready":
    case "Delivered":
    case "Answered":
      return "success";
    case "Running":
    case "Preparing":
    case "Delivering":
      return "info";
    case "AwaitingApproval":
    case "Waiting":
    case "Pending":
    case "Open":
      return "warning";
    case "Failed":
    case "Rejected":
    case "Blocked":
      return "danger";
    default:
      return "neutral";
  }
}

/** resultTone maps a check result (pass/fail) to a visual tone. */
export function resultTone(result: string): Tone {
  switch (result) {
    case "pass":
      return "success";
    case "fail":
      return "danger";
    default:
      return "neutral";
  }
}

/** summariseCheck renders an item's lastCheck as the one-line evidence the detail shows. */
export function summariseCheck(lastCheck: CheckSummary | undefined): string {
  if (!lastCheck) {
    return "No check yet";
  }
  const evidence = lastCheck.evidenceRef ? ` (evidence ${lastCheck.evidenceRef})` : "";
  return `${lastCheck.name}: ${lastCheck.result}${evidence}`;
}

/**
 * filterItems narrows the items list to those matching a free-text query (case-insensitive) over the fields the list
 * shows: title, name, phase, stage and message. An empty query returns the items unchanged, so the list and the search
 * share one pure predicate (ADR-0106 §1).
 */
export function filterItems(items: ItemSummary[], query: string): ItemSummary[] {
  const q = query.trim().toLowerCase();
  if (!q) {
    return items;
  }
  return items.filter((item) =>
    [item.title, item.name, item.phase, item.stage, item.message]
      .filter((field) => field !== "")
      .some((field) => field.toLowerCase().includes(q)),
  );
}

/** The observed and reported records, each in sequence order. */
export interface TranscriptGroups {
  observed: TranscriptEntry[];
  reported: TranscriptEntry[];
}

/**
 * groupTranscript keeps the factory-observed record and the runtime-reported events in separate, sequence-ordered
 * groups, so the viewer can render them distinctly (ADR-0080 §8).
 */
export function groupTranscript(transcript: Transcript): TranscriptGroups {
  const bySeq = (a: TranscriptEntry, b: TranscriptEntry): number => a.seq - b.seq;
  return {
    observed: [...transcript.observed].sort(bySeq),
    reported: [...transcript.reported].sort(bySeq),
  };
}

/**
 * shortMessage shortens an item message for one list row (ADR-0192): a long message is cut at its first clause (the
 * text before the first ": ") when that clause is meaningful; the full text stays available on hover.
 */
export function shortMessage(message: string, max = 80): string {
  const m = message.trim().replace(/\s+/g, " ");
  if (m.length <= max) {
    return m;
  }
  const i = m.indexOf(": ");
  return i >= 8 && i <= max ? m.slice(0, i) : m;
}

/** checkTone maps a check result to a chip tone for the items list's evidence column (ADR-0192). */
export function checkTone(lastCheck: CheckSummary | undefined): Tone {
  if (!lastCheck) return "neutral";
  if (lastCheck.result === "pass") return "success";
  if (lastCheck.result === "fail" || lastCheck.result === "error") return "danger";
  return "warning";
}
