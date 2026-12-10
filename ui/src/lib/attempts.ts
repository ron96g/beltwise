// Newest attempts (ADR-0156, ADR-0190 §3): retries accumulate as `…-r<round>[-a<attempt>]` siblings of one base name.
// The console shows the newest of each group and folds the rest; the rule is the control plane's `loop.NewestAttempts`.

const SUFFIX = /^(.*)-r(\d+)(?:-a(\d+))?$/;

/** attemptOf splits a name into its attempt-free base and its (round, attempt); a name without a suffix is its own base. */
export function attemptOf(name: string): { base: string; round: number; attempt: number } {
  const m = SUFFIX.exec(name);
  if (!m) return { base: name, round: 0, attempt: 0 };
  return { base: m[1] ?? name, round: Number(m[2]), attempt: m[3] ? Number(m[3]) : 1 };
}

export interface AttemptGroup<T> {
  base: string;
  newest: T;
  /** The earlier attempts, newest first. */
  earlier: T[];
}

/** groupAttempts groups items by the base of `nameOf(item)`, newest first within a group, groups in first-seen order. */
export function groupAttempts<T>(items: T[], nameOf: (item: T) => string): AttemptGroup<T>[] {
  const groups = new Map<string, { item: T; round: number; attempt: number; seq: number }[]>();
  items.forEach((item, seq) => {
    const { base, round, attempt } = attemptOf(nameOf(item));
    const g = groups.get(base) ?? [];
    g.push({ item, round, attempt, seq });
    groups.set(base, g);
  });
  return [...groups.entries()].map(([base, g]) => {
    const sorted = [...g].sort((a, b) => b.round - a.round || b.attempt - a.attempt || b.seq - a.seq);
    return { base, newest: sorted[0]!.item, earlier: sorted.slice(1).map((x) => x.item) };
  });
}

/** stripSandboxHeader drops the `=== sandbox: …` evidence header lines (they stay in the log drawer). */
export function stripSandboxHeader(log: string): string {
  return log
    .split("\n")
    .filter((l) => !/^=== sandbox/.test(l.trim()))
    .join("\n")
    .trim();
}
