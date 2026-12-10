// Feedback through Rivet (ADR-0148): Rivet proposes anchored notes — each on a live artifact of the item, with a quote
// taken verbatim from it — and the human approves them in one card. Pure, so the anchoring is testable; the chat route
// runs it server-side before any card is shown, and a note that does not anchor is a repair error for the model.

import type { ArtifactSummary, ItemDetail } from "../api";

export interface ProposedNote {
  artifact: string;
  quote: string;
  comment: string;
}

/** An anchored note: the artifact it is on, as the card shows it. */
export interface AnchoredNote extends ProposedNote {
  type: string;
  stage: string;
}

export interface NoteProblem {
  note: number;
  problem: string;
  repair: string;
}

/** normalize collapses whitespace, so a quote matches across line breaks and indentation. */
export function normalize(s: string): string {
  return s.replace(/\s+/g, " ").trim();
}

/** stringLeaves is a JSON document's string values in order — the text the console renders for a JSON artifact. */
function stringLeaves(v: unknown, out: string[] = []): string[] {
  if (typeof v === "string") out.push(v);
  else if (Array.isArray(v)) v.forEach((x) => stringLeaves(x, out));
  else if (v && typeof v === "object") Object.values(v).forEach((x) => stringLeaves(x, out));
  return out;
}

/** quoteOccurs reports whether the quote is verbatim (whitespace-normalised) in the artifact's content or, for JSON, in
 * one of its string values. */
export function quoteOccurs(a: Pick<ArtifactSummary, "content" | "format">, quote: string): boolean {
  const q = normalize(quote);
  if (q.length < 3) return false;
  if (normalize(a.content).includes(q)) return true;
  if (a.format === "json") {
    try {
      return stringLeaves(JSON.parse(a.content)).some((s) => normalize(s).includes(q));
    } catch {
      return false;
    }
  }
  return false;
}

/** anchorNotes validates every note against the item's live artifacts; any problem is returned for the model to repair. */
export function anchorNotes(detail: Pick<ItemDetail, "artifacts">, notes: ProposedNote[]): { notes: AnchoredNote[] } | { problems: NoteProblem[] } {
  const live = detail.artifacts ?? [];
  const problems: NoteProblem[] = [];
  const out: AnchoredNote[] = [];
  if (notes.length === 0) return { problems: [{ note: 0, problem: "no notes", repair: "propose at least one note" }] };
  notes.forEach((n, i) => {
    const a = live.find((x) => x.name === n.artifact);
    if (!a) {
      problems.push({
        note: i + 1,
        problem: `artifact "${n.artifact}" is not a live artifact of the item (superseded or unknown)`,
        repair: `use one of: ${live.map((x) => `${x.name} (${x.type}, ${x.stage})`).join(", ") || "none"} — call get_artifact to read it`,
      });
      return;
    }
    if (!n.comment?.trim()) {
      problems.push({ note: i + 1, problem: "the comment is empty", repair: "say what the agent should change" });
      return;
    }
    if (!quoteOccurs(a, n.quote ?? "")) {
      problems.push({
        note: i + 1,
        problem: `the quote is not verbatim in ${a.name}`,
        repair: "re-read the artifact with get_artifact and copy an exact passage (a sentence or a value) as the quote",
      });
      return;
    }
    out.push({ artifact: a.name, type: a.type, stage: a.stage, quote: normalize(n.quote), comment: n.comment.trim() });
  });
  return problems.length ? { problems } : { notes: out };
}
