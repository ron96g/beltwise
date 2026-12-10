// Pure helpers for the console's live updates (ADR-0133 §4): the console subscribes to the control plane's change
// stream (an SSE stream fed by a Kubernetes watch) through the same-origin seam and re-fetches only the affected view.

/** A change notice: which resource changed and the work item it belongs to. It never carries spec or status. */
export interface ChangeEvent {
  type: string;
  kind: string;
  name: string;
  namespace: string;
  item?: string;
}

/** The DOM event the live control re-broadcasts each change notice under, so other widgets re-fetch on a change. */
export const CHANGE_EVENT = "factory:change";

/** eventsPath is the same-origin path of the change stream, optionally filtered to one work item. */
export function eventsPath(item?: string): string {
  const base = "/api/ui/api/v1/events";
  return item ? `${base}?item=${encodeURIComponent(item)}` : base;
}

/** backoffMs is the reconnect delay after `attempt` consecutive failures: 1s doubling, capped at 30s. */
export function backoffMs(attempt: number): number {
  const n = Math.max(0, Math.floor(attempt));
  return Math.min(30_000, 1000 * 2 ** Math.min(n, 5));
}

/** parseChange parses one `change` event's data; anything that is not a change notice is null. */
export function parseChange(data: string): ChangeEvent | null {
  try {
    const v = JSON.parse(data) as Partial<ChangeEvent>;
    if (typeof v.kind === "string" && typeof v.name === "string") {
      return { type: v.type ?? "", kind: v.kind, name: v.name, namespace: v.namespace ?? "", item: v.item || undefined };
    }
  } catch {
    // not JSON: ignored
  }
  return null;
}

/** The DOM event asking the item view to show a stage (select its phase); detail: { stage }. */
export const SHOW_STAGE_EVENT = "factory:show-stage";

/** The live connection's state (ADR-0194 §6): connected, (re)connecting, or paused by the human. */
export type LiveState = "live" | "connecting" | "paused";

/** The header badge's state: the live state, or offline when the UI API is unreachable (offline wins). */
export type HeaderLiveState = LiveState | "offline";

/** The sessionStorage key that remembers a pause for the browser session. */
export const LIVE_PAUSED_KEY = "factory:live-paused";

/** streamItem narrows the change stream on an item page (`/items/{name}`) to that item; elsewhere it is unfiltered. */
export function streamItem(pathname: string | null | undefined): string | undefined {
  const m = /^\/items\/([^/?#]+)/.exec(pathname ?? "");
  return m ? decodeURIComponent(m[1]!) : undefined;
}

/** headerState combines the UI API's reachability with the live connection's state. */
export function headerState(online: boolean, live: LiveState): HeaderLiveState {
  return online ? live : "offline";
}

/** HEADER_LABELS are the badge's visible labels per state. */
export const HEADER_LABELS: Record<HeaderLiveState, string> = {
  live: "Live",
  connecting: "Connecting…",
  paused: "Paused",
  offline: "Offline",
};
