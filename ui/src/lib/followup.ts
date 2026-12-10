import type { ItemDetail } from "./api";

/** One thread verdict of a follow-up round (pr-review-report v5, ADR-0172). */
export interface ThreadVerdict {
  threadId: string;
  verdict: "addressed" | "follow-up" | "hand-over" | string;
  body?: string;
}

/** A factory thread a follow-up round handed over to a human, with its link when the round's pr-context has one. */
export interface HandedOverThread {
  threadId: string;
  path?: string;
  line?: number;
  url?: string;
  round: string;
}

interface Thread {
  threadId?: string;
  path?: string;
  line?: number;
  comments?: { url?: string }[];
}

function parse<T>(content: string): T | undefined {
  try {
    return JSON.parse(content) as T;
  } catch {
    return undefined;
  }
}

/**
 * handedOverThreads lists the threads the item's approved follow-up rounds handed over (ADR-0172 §7): a report counts
 * once a live approval at its stage was decided `approve` at or after it was recorded. The newest verdict per thread
 * wins, so a thread a later round addressed is no longer listed.
 */
export function handedOverThreads(detail: Pick<ItemDetail, "artifacts" | "approvals">): HandedOverThread[] {
  const artifacts = [...(detail.artifacts ?? [])].sort((a, b) => (a.createdAt ?? "").localeCompare(b.createdAt ?? ""));
  const approved = (stage: string, at?: string) =>
    (detail.approvals ?? []).some(
      (a) => a.stage === stage && a.decision === "approve" && !a.superseded && (a.createdAt ?? "") >= (at ?? ""),
    );
  const links = new Map<string, Thread>();
  for (const a of artifacts) {
    if (a.type !== "pr-context") continue;
    for (const t of parse<{ reviewThreads?: Thread[] }>(a.content)?.reviewThreads ?? []) if (t.threadId) links.set(t.threadId, t);
  }
  const latest = new Map<string, HandedOverThread | null>();
  for (const a of artifacts) {
    if (a.type !== "pr-review-report") continue;
    const report = parse<{ round?: string; threads?: ThreadVerdict[] }>(a.content);
    if (report?.round !== "follow-up" || !approved(a.stage, a.createdAt)) continue;
    for (const t of report.threads ?? []) {
      const link = links.get(t.threadId);
      latest.set(
        t.threadId,
        t.verdict === "hand-over"
          ? { threadId: t.threadId, path: link?.path, line: link?.line, url: link?.comments?.[0]?.url, round: a.name }
          : null,
      );
    }
  }
  return [...latest.values()].filter((t): t is HandedOverThread => t !== null);
}

/** verdictLabel is how the console names a thread verdict. */
export function verdictLabel(v: string): string {
  return { addressed: "addressed 👍", "follow-up": "follow-up comment", "hand-over": "handed over 👀" }[v] ?? v;
}
