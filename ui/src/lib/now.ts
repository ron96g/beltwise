// What is happening now (ADR-0152): the item's Now strip, derived from the item detail's activity and phase. Pure, so
// the wording and the stale rule are testable.

import type { ActivitySummary, ItemDetail } from "./api";
import { blockedState } from "./blocked";

export interface NowLine {
  key: string;
  text: string;
  /** What "Watch live" opens; absent for a waiting line. */
  watch?: { kind: "run" | "check"; name: string };
  /** The activity has been silent longer than the stale threshold. */
  stale?: boolean;
  staleText?: string;
  tone: "running" | "queued" | "waiting";
}

/** duration renders seconds as `6m 12s` / `1h 02m` / `40s`. */
export function duration(seconds: number): string {
  const s = Math.max(0, Math.floor(seconds));
  if (s < 60) return `${s}s`;
  const m = Math.floor(s / 60);
  if (m < 60) return `${m}m ${String(s % 60).padStart(2, "0")}s`;
  return `${Math.floor(m / 60)}h ${String(m % 60).padStart(2, "0")}m`;
}

// Without a clock (the server render, before hydration) no relative time is shown, so both renders agree.
const since = (iso: string | undefined, now: number | null) => (iso && now !== null ? (now - Date.parse(iso)) / 1000 : undefined);

function activityLine(a: ActivitySummary, now: number | null, staleAfter: number): NowLine {
  const parts: string[] = [];
  if (a.kind === "run") {
    parts.push(`agent ${a.agent ?? "?"}`);
    if (a.step && a.step !== a.unit) parts.push(`step ${a.step}`);
  } else {
    parts.push(`check ${a.check ?? a.name}`);
    if (a.scope) parts.push(a.scope);
  }
  if (a.unit) parts.push(`unit ${a.unit}`);
  if (a.attempt && a.attempt > 1) parts.push(`attempt ${a.attempt}`);
  const queued = a.phase === "Pending";
  const elapsed = since(a.startedAt, now);
  if (queued) parts.push("queued");
  else if (elapsed !== undefined) parts.push(duration(elapsed));
  if (a.kind === "run" && a.modelCalls) parts.push(`${a.modelCalls} model call${a.modelCalls === 1 ? "" : "s"}`);
  const quiet = since(a.lastAt, now) ?? elapsed;
  if (a.lastAt && quiet !== undefined) parts.push(a.kind === "run" ? `last: ${a.last ?? "activity"} ${duration(quiet)} ago` : `last output ${duration(quiet)} ago`);
  const stale = !queued && quiet !== undefined && quiet > staleAfter;
  return {
    key: a.name,
    text: parts.join(" · "),
    watch: { kind: a.kind, name: a.name },
    stale,
    staleText: stale ? `no output for ${duration(quiet!)}` : undefined,
    tone: queued ? "queued" : "running",
  };
}

/** attemptLabel is a Unit's attempt chip (ADR-0156): "attempt 2/4 · repo/check failed"; "" for a first attempt. */
export function attemptLabel(u: { attempt?: number; maxAttempts?: number; failedCheck?: string }): string {
  if (!u.attempt || (u.attempt <= 1 && !u.failedCheck)) return "";
  const parts = [`attempt ${u.attempt}${u.maxAttempts ? `/${u.maxAttempts}` : ""}`];
  if (u.failedCheck) parts.push(`${u.failedCheck} failed`);
  return parts.join(" · ");
}

/** nowLines is the Now strip: what runs or is queued, else what waits for a human. */
export function nowLines(
  detail: Pick<ItemDetail, "item" | "activity" | "staleAfterSeconds"> & Partial<Pick<ItemDetail, "clarifications" | "outbox" | "recovery">>,
  now: number | null = Date.now()): NowLine[] {
  const staleAfter = detail.staleAfterSeconds && detail.staleAfterSeconds > 0 ? detail.staleAfterSeconds : 300;
  const lines = (detail.activity ?? []).map((a) => activityLine(a, now, staleAfter));
  const phase = detail.item.phase;
  // The Action required panel says what exactly; the strip only says what the item waits for (ADR-0165 §2).
  if (phase === "AwaitingApproval") {
    lines.push({ key: "waiting", text: "waiting for you: a decision (see Action required)", tone: "waiting" });
  }
  const blocked = blockedState(detail);
  if (blocked) {
    const text = blocked.cause === "clarification" ? "waiting for you: answers (see Action required)" : `blocked — ${blocked.remedy.replace(/\.$/, "")} (see Action required)`;
    lines.push({ key: "waiting", text, tone: "waiting" });
  }
  // A stall the engine detected and handled (ADR-0178 §3): shown on the Now strip until the item is terminal.
  const stall = detail.recovery?.stall;
  if (stall && phase !== "Done" && phase !== "Closed" && phase !== "Failed") {
    const action = stall.action ? ` — ${stall.action}` : "";
    lines.push({ key: "stalled", text: `stalled (${stall.class}): ${stall.reason}${action}`, tone: "waiting" });
  }
  return lines;
}
