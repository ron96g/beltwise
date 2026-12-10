// The verification report's console model (ADR-0159): the v1 shape, its six criterion statuses and their colours, and
// the one-glance summary. A value that is not the v1 shape (e.g. a pre-ADR-0159 YAML report) is not a report here, so
// the console falls back to its generic rendering.

export const CRITERION_STATUSES = [
  "verified",
  "failed",
  "satisfied-by-inspection",
  "awaiting-evidence",
  "manual-review-pending",
  "not-covered",
] as const;
export type CriterionStatus = (typeof CRITERION_STATUSES)[number];

export interface ReportCriterion {
  id: string;
  description?: string;
  status: CriterionStatus;
  evidence: string;
  checks?: string[];
  manualReviews?: string[];
}

export interface VerificationReport {
  commit: string;
  repositories?: string[];
  outcome: string;
  evidenceSummary: string;
  criteria: ReportCriterion[];
  gaps: string[];
}

/** The console's badge colours: lime is done/passing, red failing, yellow waiting, cyan in-progress (theme.ts). */
export const STATUS_COLOR: Record<CriterionStatus, string> = {
  verified: "lime",
  failed: "red",
  "satisfied-by-inspection": "cyan",
  "awaiting-evidence": "yellow",
  "manual-review-pending": "violet",
  "not-covered": "gray",
};

export const OUTCOME_COLOR: Record<string, string> = { pass: "lime", partial: "yellow", fail: "red" };

const STATUS_LABEL: Record<CriterionStatus, string> = {
  verified: "verified",
  failed: "failed",
  "satisfied-by-inspection": "by inspection",
  "awaiting-evidence": "awaiting evidence",
  "manual-review-pending": "manual",
  "not-covered": "not covered",
};

const isStatus = (s: unknown): s is CriterionStatus => typeof s === "string" && (CRITERION_STATUSES as readonly string[]).includes(s);

/** asVerificationReport returns the value as a v1 report, or undefined when it is not one (legacy or drifted). */
export function asVerificationReport(value: unknown): VerificationReport | undefined {
  if (!value || typeof value !== "object" || Array.isArray(value)) return undefined;
  const v = value as Record<string, unknown>;
  if (typeof v.outcome !== "string" || !Array.isArray(v.criteria)) return undefined;
  const criteria = v.criteria as unknown[];
  if (!criteria.every((c) => c && typeof c === "object" && typeof (c as ReportCriterion).id === "string" && isStatus((c as ReportCriterion).status))) {
    return undefined;
  }
  return {
    commit: typeof v.commit === "string" ? v.commit : "",
    repositories: Array.isArray(v.repositories) ? v.repositories.filter((r): r is string => typeof r === "string") : undefined,
    outcome: v.outcome,
    evidenceSummary: typeof v.evidenceSummary === "string" ? v.evidenceSummary : "",
    criteria: criteria as ReportCriterion[],
    gaps: Array.isArray(v.gaps) ? v.gaps.filter((g): g is string => typeof g === "string") : [],
  };
}

/** statusLabel is a criterion status as read in the console. */
export function statusLabel(s: CriterionStatus): string {
  return STATUS_LABEL[s];
}

/** reportSummary is the stage-card line, e.g. "2/6 verified · 3 awaiting evidence · 1 manual". */
export function reportSummary(r: VerificationReport): string {
  const counts = new Map<CriterionStatus, number>();
  for (const c of r.criteria) counts.set(c.status, (counts.get(c.status) ?? 0) + 1);
  const parts = [`${counts.get("verified") ?? 0}/${r.criteria.length} verified`];
  for (const s of CRITERION_STATUSES) {
    if (s !== "verified" && counts.get(s)) parts.push(`${counts.get(s)} ${STATUS_LABEL[s]}`);
  }
  return parts.join(" · ");
}

const CODE_REF = /(?:[\w.-]+:)?[\w./-]+\.[A-Za-z0-9]+:\d+(?:-\d+)?/g;

/** codeRefs wraps bare `repo:path:line` references in code spans so they read as code; existing code spans are kept. */
export function codeRefs(md: string): string {
  return md
    .split(/(`[^`]*`)/)
    .map((part) => (part.startsWith("`") ? part : part.replace(CODE_REF, (m) => "`" + m + "`")))
    .join("");
}
