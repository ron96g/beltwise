// The explain prompt and its bounded context (ADR-0144 §2). Pure, so assembly and budget trimming are testable.

import type { ItemDetail, RunSummary, TranscriptEntry } from "../api";
import { artifactText } from "../rivet/read-tools";

/** The fixed contract appended to the producing agent's own persona. */
export const EXPLAIN_CONTRACT = [
  "## Explain contract",
  "You are answering a human's question about work you already did in an earlier run. Answer in your own voice.",
  "- Quote the passage or the record you rely on; say what you did and why.",
  "- If the record does not show it, say you do not know — never invent.",
  "- You cannot and must not produce or change artifacts, code or decisions. You have read-only tools only.",
  "- If a change is warranted, suggest leaving Feedback on the passage or restarting the stage.",
  "- Be concise.",
].join("\n");

/** The transcript budget, in characters (~4 characters per token). */
export const TRANSCRIPT_BUDGET_CHARS = 24_000;
const ENTRY_CLIP = 2_000;

export function explainSystem(agentPrompt: string | undefined, agent: string): string {
  return `${agentPrompt?.trim() || `You are the factory agent "${agent}".`}\n\n${EXPLAIN_CONTRACT}`;
}

function words(s: string): Set<string> {
  return new Set(s.toLowerCase().match(/[a-z0-9_]{4,}/g) ?? []);
}

/**
 * trimTranscript keeps the entries that fit the budget: entries that share words with the quote/question first, then
 * the newest; each entry is clipped, and the kept entries are returned in their original order with the count dropped.
 */
export function trimTranscript(entries: TranscriptEntry[], focus: string, budget = TRANSCRIPT_BUDGET_CHARS) {
  const focusWords = words(focus);
  const scored = entries.map((e, i) => {
    const w = words(e.content);
    let overlap = 0;
    for (const x of focusWords) if (w.has(x)) overlap++;
    return { e: { ...e, content: e.content.length > ENTRY_CLIP ? e.content.slice(0, ENTRY_CLIP) + "…" : e.content }, i, overlap };
  });
  const order = [...scored].sort((a, b) => b.overlap - a.overlap || b.i - a.i);
  const keep = new Set<number>();
  let used = 0;
  for (const s of order) {
    const cost = s.e.content.length + 16;
    if (used + cost > budget) continue;
    keep.add(s.i);
    used += cost;
  }
  return { entries: scored.filter((s) => keep.has(s.i)).map((s) => s.e), dropped: entries.length - keep.size };
}

export interface ExplainContextInput {
  detail: ItemDetail;
  run: RunSummary;
  observed: TranscriptEntry[];
  question: string;
  quote?: string;
  thread?: { question: string; answer: string }[];
  budget?: number;
}

/** explainContext is the user-side context message: quote + artifact, inputs by name, the trimmed observed record. */
export function explainContext(input: ExplainContextInput): string {
  const { detail, run, quote, question } = input;
  const produced = (detail.artifacts ?? []).filter((a) => a.producedBy?.name === run.name).map((a) => `${a.name} (${a.type})`);
  const t = trimTranscript(input.observed, `${quote ?? ""} ${question}`, input.budget);
  const lines = [
    `# Your earlier run: ${run.name}`,
    `Item: ${detail.item.name} — ${detail.item.title}`,
    `Stage/step: ${run.stage}/${run.step}; outcome: ${run.result?.outcome ?? run.phase}`,
    run.result?.summary ? `Your summary: ${run.result.summary}` : "",
    `Inputs (read with get_run_input): ${(run.inputs ?? []).join(", ") || "none"}`,
    `Artifacts you produced (read with get_artifact): ${produced.join(", ") || "none"}`,
    quote ? `\n## The passage the human selected\n> ${quote.split("\n").join("\n> ")}` : "",
    ...(input.observed.length > 0
      ? [
          `\n## Your observed record (the factory's record of your model and tool calls; ${t.dropped} older/less relevant entries omitted — page with get_transcript_page)`,
          ...t.entries.map((e) => `[${e.seq}] ${e.role}: ${e.content}`),
        ]
      : [
          // The record may be gone (it is not retained across a control-plane restart): degrade to the artifacts.
          `\n## Your observed record is unavailable`,
          "The record of this run's model and tool calls was not retained. Answer from the artifacts you produced and your inputs, and tell the human the record is unavailable when your answer depends on it.",
          ...producedText(detail, run.name, input.budget ?? TRANSCRIPT_BUDGET_CHARS),
        ]),
  ];
  for (const turn of input.thread ?? []) lines.push(`\n## Earlier in this conversation\nQ: ${turn.question}\nA: ${turn.answer}`);
  lines.push(`\n## The question\n${question}`);
  return lines.filter((l) => l !== "").join("\n");
}

/** The read-only tools an explanation may use — and nothing else (ADR-0144 §2). */
export const EXPLAIN_TOOL_NAMES = ["get_artifact", "get_run_input", "get_transcript_page"] as const;

/** resolveRun picks the run to explain: the named run, else the newest live run of a stage/step or of an artifact. */
export function resolveRun(detail: ItemDetail, t: { run?: string; stage?: string; step?: string; artifact?: string }): RunSummary | undefined {
  if (t.run) return detail.runs.find((r) => r.name === t.run);
  const live = detail.runs.filter((r) => !r.superseded && !r.askAbout);
  if (t.artifact) {
    const a = (detail.artifacts ?? []).find((x) => x.name === t.artifact);
    return a?.producedBy ? detail.runs.find((r) => r.name === a.producedBy!.name) : undefined;
  }
  return [...live].reverse().find((r) => (!t.stage || r.stage === t.stage) && (!t.step || r.step === t.step));
}

/** producedText is the run's own artifacts as text, bounded — the fallback context when the record is unavailable. */
function producedText(detail: ItemDetail, run: string, budget: number): string[] {
  const out: string[] = [];
  let left = budget;
  for (const a of (detail.artifacts ?? []).filter((x) => x.producedBy?.name === run)) {
    if (left <= 0) break;
    const text = artifactText(a).slice(0, left);
    out.push(`\n### ${a.name} (${a.type})\n${text}`);
    left -= text.length;
  }
  return out;
}
