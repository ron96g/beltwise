// Pure fold-state helpers for the item detail's collapsible cards (ADR-0133 §5). The fold state of each card is kept
// client-side per item and card, so a human's choice survives a reload; nothing is sent to the control plane.

/** The minimal storage the fold state needs (localStorage satisfies it). */
export interface FoldStorage {
  getItem(key: string): string | null;
  setItem(key: string, value: string): void;
}

/** foldKey is the storage key of one card of one item. */
export function foldKey(item: string, card: string): string {
  return `factory.fold.${item}.${card}`;
}

/** readFold returns the stored open state, or the default when nothing (or garbage) is stored. */
export function readFold(storage: FoldStorage | undefined, key: string, defaultOpen: boolean): boolean {
  try {
    const v = storage?.getItem(key);
    if (v === "open") return true;
    if (v === "folded") return false;
  } catch {
    // storage unavailable (private mode): fall back to the default
  }
  return defaultOpen;
}

/** writeFold stores the open state. */
export function writeFold(storage: FoldStorage | undefined, key: string, open: boolean): void {
  try {
    storage?.setItem(key, open ? "open" : "folded");
  } catch {
    // storage unavailable: the state is simply not persisted
  }
}

/** stageDefaultOpen is a stage card's default: completed (and superseded/pending) stages fold, live ones expand. */
export function stageDefaultOpen(state: string): boolean {
  return state === "active" || state === "waiting-at-gate" || state === "failed";
}
