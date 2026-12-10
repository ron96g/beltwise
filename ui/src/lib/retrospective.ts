// The retrospective-report's pure model (ADR-0196, AC-RT1-8..11): the report's shape, readable metric labels, the
// effect line, and short labels for the run names its evidence cites, grouped by work item. Pure, so it is unit-tested.

export interface Scope {
  kind: string;
  name: string;
}

/** MetricDisplay is a metric's registered display, filled by the factory (ADR-0196 §3). */
export interface MetricDisplay {
  label: string;
  unit: "percent" | "perRun" | "count" | "seconds" | string;
  unitNoun?: string;
  direction: "lower" | "higher" | string;
  sampleNoun: string;
}

export interface Effect {
  display?: MetricDisplay;
  metric: string;
  scope: Scope;
  target: number;
  minSamples?: number;
  baseline?: { value: number; samples: number };
}

export interface ActionItem {
  id: string;
  question?: string;
  target?: { kind: string; name: string };
  problem?: string;
  proposal?: string;
  evidence?: string[];
  expectedEffect?: Effect;
  recommendation?: string;
  choice?: string;
  note?: string;
}

export interface Issue {
  title: string;
  detail?: string;
  evidence?: string[];
}

export interface PreviousEffect {
  retrospective?: string;
  actionItem: string;
  proposal?: string;
  metric: string;
  scope: Scope;
  baseline: { value: number; samples: number };
  target?: number;
  current: { value: number; samples: number };
  minSamples?: number;
  verdict: string;
  display?: MetricDisplay;
}

export interface RetrospectiveReport {
  window: string;
  summary: string;
  wentWell: string[];
  issues: Issue[];
  decisions: ActionItem[];
  resolved: ActionItem[];
  previousEffects: PreviousEffect[];
}

const arr = <T>(v: unknown): T[] => (Array.isArray(v) ? (v as T[]) : []);
const str = (v: unknown): string => (typeof v === "string" ? v : "");

/** asRetrospectiveReport reads a report, or null when the value is not one (the generic view then renders it). */
export function asRetrospectiveReport(value: unknown): RetrospectiveReport | null {
  if (!value || typeof value !== "object" || Array.isArray(value)) return null;
  const v = value as Record<string, unknown>;
  if (typeof v.summary !== "string" || !Array.isArray(v.decisions)) return null;
  return {
    window: str(v.window),
    summary: v.summary,
    wentWell: arr<unknown>(v.wentWell).map(str).filter(Boolean),
    issues: arr<Issue>(v.issues).filter((i) => i && typeof i.title === "string"),
    decisions: arr<ActionItem>(v.decisions).filter((d) => d && typeof d.id === "string"),
    resolved: arr<ActionItem>(v.resolved).filter((d) => d && typeof d.id === "string"),
    previousEffects: arr<PreviousEffect>(v.previousEffects).filter((p) => p && typeof p.verdict === "string"),
  };
}

/** actionItems are every action item of the report, open and decided, by id. */
export function actionItems(r: RetrospectiveReport): Map<string, ActionItem> {
  return new Map([...r.decisions, ...r.resolved].map((d) => [d.id, d]));
}

/** displayOf is the effect's registered display; without one (an older report) a neutral, metric-agnostic default. */
export function displayOf(e: { metric: string; display?: MetricDisplay }): MetricDisplay {
  return e.display ?? { label: e.metric.replaceAll("-", " "), unit: "count", direction: "lower", sampleNoun: "samples" };
}

/** targetLabel is a target chip's text, e.g. "Skill · specialist-review". */
export function targetLabel(t?: { kind: string; name: string }): string {
  return t ? `${t.kind} · ${t.name}` : "";
}

const round = (v: number, digits: number) => {
  const f = 10 ** digits;
  return String(Math.round(v * f) / f);
};

/** formatValue renders a value in the metric's unit: "38.5 %", "2.75 refusals per run", "2 attempts", "90 s". */
export function formatValue(v: number, d: MetricDisplay): string {
  switch (d.unit) {
    case "percent":
      return `${round(v * 100, 1)} %`;
    case "perRun":
      return `${round(v, 2)} ${d.unitNoun ?? ""} per run`.replace("  ", " ");
    case "seconds":
      return v >= 120 ? `${round(v / 60, 1)} min` : `${round(v, 0)} s`;
    default:
      return d.unitNoun ? `${round(v, 2)} ${d.unitNoun}` : round(v, 3);
  }
}

/** goalText is "≤ 10 %" (lower is better) or "≥ 80 %". */
export function goalText(target: number, d: MetricDisplay): string {
  return `${d.direction === "higher" ? "≥" : "≤"} ${formatValue(target, d)}`;
}

/** hasBaseline reports whether the effect has a measured baseline. */
export function hasBaseline(e: Effect): boolean {
  return !!e.baseline && e.baseline.samples > 0;
}

/** effectSentence is the plain-language effect: "Refused publishes (branch-findings) · now 38.5 % → goal ≤ 10 % · lower is better". */
export function effectSentence(e: Effect): string {
  const d = displayOf(e);
  const now = hasBaseline(e) ? `now ${formatValue(e.baseline!.value, d)}` : "no measurement yet";
  return `${d.label} (${e.scope.name}) · ${now} → goal ${goalText(e.target, d)} · ${d.direction === "higher" ? "higher" : "lower"} is better`;
}

/** sampleCaption says what the baseline rests on and when the effect is judged. */
export function sampleCaption(e: Effect): string {
  const d = displayOf(e);
  const min = e.minSamples ?? 5;
  const measured = hasBaseline(e) ? `measured over ${e.baseline!.samples} ${d.sampleNoun}` : `no ${d.sampleNoun} measured yet`;
  return `${measured}; re-checked at the next retrospective once ≥ ${min} new ${d.sampleNoun} used the changed definition`;
}

/** gapText is the relative distance from now to the goal, e.g. "−74 % to goal" (empty without a baseline). */
export function gapText(now: number, goal: number): string {
  if (now === 0) return goal === 0 ? "at goal" : "";
  const pct = Math.round(((goal - now) / now) * 100);
  if (pct === 0) return "at goal";
  return `${pct < 0 ? "−" : "+"}${Math.abs(pct)} % to goal`;
}

/** fewData is the low-sample note, e.g. "few data (n=4)", or empty when the baseline is enough. */
export function fewData(e: Effect): string {
  const n = e.baseline?.samples ?? 0;
  return n < (e.minSamples ?? 5) ? `few data (n=${n})` : "";
}

/** verdictSentence is "improved: 38.5 % → 12 %". */
export function verdictSentence(p: PreviousEffect): string {
  const d = displayOf(p);
  return `${p.verdict.replaceAll("-", " ")}: ${formatValue(p.baseline.value, d)} → ${formatValue(p.current.value, d)}`;
}

/** scaleMax is the bar's upper bound: a little above the largest value shown (a rate never beyond 100 %). */
export function scaleMax(values: number[], d: MetricDisplay): number {
  const max = Math.max(...values, 0) * 1.15 || 1;
  return d.unit === "percent" ? Math.min(1, max) || 1 : max;
}

/** EvidenceRef is one cited resource with a short label and the work item it belongs to. */
export interface EvidenceRef {
  name: string;
  item: string;
  label: string;
  /** isRun: the name is a run's (ends in a round), so it links to the run inspector. */
  isRun: boolean;
}

/**
 * evidenceRef shortens a resource name: "controlplane-pull-requests-887-analyze-specialist-review-design-r4" →
 * item "controlplane-pull-requests-887", label "887 · design · r4" (the item number, the last word of the step, the
 * round). A name without an item number keeps its tail.
 */
export function evidenceRef(name: string): EvidenceRef {
  const round = /-(r\d+(?:-a\d+)?)$/.exec(name);
  const base = round ? name.slice(0, round.index) : name;
  const numbered = /^(.*?-(\d+))-(.+)$/.exec(base);
  if (numbered) {
    const [, item = "", number = "", rest = ""] = numbered;
    const parts = [number, rest.split("-").at(-1) ?? rest];
    if (round?.[1]) parts.push(round[1]);
    return { name, item, label: parts.join(" · "), isRun: !!round };
  }
  const words = base.split("-");
  const tail = words.slice(-2).join("-");
  return { name, item: words.slice(0, Math.max(1, words.length - 3)).join("-"), label: round?.[1] ? `${tail} · ${round[1]}` : tail, isRun: !!round };
}

/** groupEvidence groups cited names by work item, keeping first-seen order. */
export function groupEvidence(names: string[]): { item: string; refs: EvidenceRef[] }[] {
  const groups = new Map<string, EvidenceRef[]>();
  for (const n of names) {
    const ref = evidenceRef(n);
    groups.set(ref.item, [...(groups.get(ref.item) ?? []), ref]);
  }
  return [...groups].map(([item, refs]) => ({ item, refs }));
}

/** evidenceCount is "9 runs" / "3 references". */
export function evidenceCount(names: string[]): string {
  const runs = names.filter((n) => evidenceRef(n).isRun).length;
  if (runs === names.length) return `${runs} run${runs === 1 ? "" : "s"}`;
  return `${names.length} reference${names.length === 1 ? "" : "s"}`;
}

export const VERDICT_COLOR: Record<string, string> = {
  improved: "lime",
  regressed: "red",
  "no-change": "gray",
  "insufficient-data": "yellow",
  "not-applied": "blue",
};

/** headerCounts is "2 action items · 3 issues · 17 runs cited". */
export function headerCounts(r: RetrospectiveReport): string {
  const cited = new Set<string>();
  for (const d of [...r.decisions, ...r.resolved]) for (const e of d.evidence ?? []) cited.add(e);
  for (const i of r.issues) for (const e of i.evidence ?? []) cited.add(e);
  const items = r.decisions.length + r.resolved.length;
  return [
    `${items} action item${items === 1 ? "" : "s"}`,
    `${r.issues.length} issue${r.issues.length === 1 ? "" : "s"}`,
    `${cited.size} cited`,
  ].join(" · ");
}
