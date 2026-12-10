// Client-side persistence for the assistant panel's open state and size (ADR-0111 §2). Like the thread (ADR-0110 §3),
// this is per-browser, unauthenticated MVP persistence: the open/closed flag and the panel size are kept in the
// browser's local storage and rehydrated on load, so a hard reload restores the panel as the person left it.
//
// The helpers are pure over a `PanelStorage` (a structural subset of the DOM `Storage`), so they are unit-testable
// without a browser, and they guard against SSR (no `window` on the server) and against a disabled/quota-full storage.
// The stored value is **validated and clamped** on load, so a corrupt or out-of-range value cannot break the panel.

/** The local-storage key the panel's open state and size are persisted under. */
export const CHAT_PANEL_STORAGE_KEY = "factory.chat.panel";

/** The smallest the panel may be; the resize handlers and the load clamp share this bound. */
export const MIN_PANEL_WIDTH = 320;
export const MIN_PANEL_HEIGHT = 320;

/** A sanity upper bound so a corrupt stored size cannot make the panel absurdly large. */
export const MAX_PANEL_WIDTH = 4096;
export const MAX_PANEL_HEIGHT = 4096;

/** The assistant panel's persisted state: whether it is open and its size in pixels. */
export interface PanelState {
  open: boolean;
  width: number;
  height: number;
}

/** The storage surface the helpers need (a structural subset of the DOM `Storage`). */
export interface PanelStorage {
  getItem(key: string): string | null;
  setItem(key: string, value: string): void;
}

/** browserPanelStorage returns the browser's local storage, or undefined on the server or when it is unavailable. */
export function browserPanelStorage(): PanelStorage | undefined {
  try {
    if (typeof window === "undefined" || !window.localStorage) {
      return undefined;
    }
    return window.localStorage;
  } catch {
    // Storage can throw when disabled (private mode, a blocked origin); persistence is a convenience, not authority.
    return undefined;
  }
}

/** clamp bounds a number to [min, max]. */
function clamp(value: number, min: number, max: number): number {
  return Math.min(Math.max(value, min), max);
}

/** finiteNumber returns the value when it is a finite number, else undefined. */
function finiteNumber(value: unknown): number | undefined {
  return typeof value === "number" && Number.isFinite(value) ? value : undefined;
}

/**
 * normalisePanelState validates an unknown value (a parsed stored value, or the state about to be saved), falling back
 * per field and clamping the size to its bounds. A non-object yields the fallback unchanged.
 */
export function normalisePanelState(value: unknown, fallback: PanelState): PanelState {
  if (typeof value !== "object" || value === null) {
    return fallback;
  }
  const record = value as Record<string, unknown>;
  const width = finiteNumber(record.width);
  const height = finiteNumber(record.height);
  return {
    open: typeof record.open === "boolean" ? record.open : fallback.open,
    width: clamp(width ?? fallback.width, MIN_PANEL_WIDTH, MAX_PANEL_WIDTH),
    height: clamp(height ?? fallback.height, MIN_PANEL_HEIGHT, MAX_PANEL_HEIGHT),
  };
}

/** loadPanelState reads the persisted panel state, returning the fallback when absent, unreadable or malformed. */
export function loadPanelState(storage: PanelStorage | undefined | null, fallback: PanelState): PanelState {
  if (!storage) {
    return fallback;
  }
  try {
    const raw = storage.getItem(CHAT_PANEL_STORAGE_KEY);
    if (!raw) {
      return fallback;
    }
    return normalisePanelState(JSON.parse(raw), fallback);
  } catch {
    return fallback;
  }
}

/**
 * savePanelState persists the panel state, clamped to its bounds. A serialization or quota error is swallowed
 * (persistence is best-effort, never authority).
 */
export function savePanelState(storage: PanelStorage | undefined | null, state: PanelState): void {
  if (!storage) {
    return;
  }
  try {
    storage.setItem(CHAT_PANEL_STORAGE_KEY, JSON.stringify(normalisePanelState(state, state)));
  } catch {
    // ignore: a full quota or a disabled storage must not break the assistant.
  }
}
