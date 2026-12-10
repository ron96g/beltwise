// Pure relative-time formatting (ADR-0112 §1). Ported from v1's `badges.tsx` `timeAgo` and made injectable, so the
// console shows when an item was created and when a phase's artifact was produced.

/**
 * timeAgo renders an ISO timestamp as a short relative time ("5m ago"), or "" when it is missing or unparseable. `now`
 * is injectable so the output is deterministic in tests.
 */
export function timeAgo(iso?: string, now: number = Date.now()): string {
  if (!iso) {
    return "";
  }
  const then = new Date(iso).getTime();
  if (!Number.isFinite(then)) {
    return "";
  }
  const s = Math.max(0, Math.round((now - then) / 1000));
  if (s < 60) {
    return `${s}s ago`;
  }
  if (s < 3600) {
    return `${Math.round(s / 60)}m ago`;
  }
  if (s < 86400) {
    return `${Math.round(s / 3600)}h ago`;
  }
  return `${Math.round(s / 86400)}d ago`;
}
