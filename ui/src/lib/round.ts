// One shared helper for the round number encoded in a run's name (ADR-0112 §1). Kept in its own module so the phase and
// stage-state derivations agree on how a round is parsed.

/** roundOf reads the round number from a run name like `item-1-implement-r3`, or 0 when the name carries none. */
export function roundOf(name: string): number {
  return Number(/-r(\d+)(?:-|$)/.exec(name)?.[1] ?? 0);
}
