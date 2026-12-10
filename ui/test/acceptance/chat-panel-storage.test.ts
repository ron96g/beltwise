// Unit test for the client-side panel persistence helpers (ADR-0111 §2, ADR-0100). The acceptance proof for AC-M12-2 is
// the browser spec (test/e2e/assistant.spec.ts); this is the fast, hermetic companion.
import assert from "node:assert/strict";
import test from "node:test";

import {
  CHAT_PANEL_STORAGE_KEY,
  MAX_PANEL_HEIGHT,
  MAX_PANEL_WIDTH,
  MIN_PANEL_HEIGHT,
  MIN_PANEL_WIDTH,
  loadPanelState,
  normalisePanelState,
  savePanelState,
  type PanelState,
  type PanelStorage,
} from "../../src/lib/chat-panel-storage.ts";

/** A tiny in-memory PanelStorage. */
function memoryStorage(seed: Record<string, string> = {}): PanelStorage {
  const map = new Map(Object.entries(seed));
  return {
    getItem: (key) => map.get(key) ?? null,
    setItem: (key, value) => void map.set(key, value),
  };
}

/** The panel's state before anything is persisted. */
const FALLBACK: PanelState = { open: false, width: 480, height: 620 };

// AC-M12-2: the assistant's open state and panel size are restored after a hard reload.
test("AC-M12-2: the panel state round-trips through storage and tolerates a missing or corrupt value", () => {
  const storage = memoryStorage();

  // Empty storage restores the fallback (closed, default size).
  assert.deepEqual(loadPanelState(storage, FALLBACK), FALLBACK);

  // A saved open state and size are restored verbatim (a reload reads what the last change wrote).
  const open: PanelState = { open: true, width: 700, height: 800 };
  savePanelState(storage, open);
  assert.deepEqual(loadPanelState(storage, FALLBACK), open);

  // A corrupt value restores the fallback rather than throwing.
  assert.deepEqual(loadPanelState(memoryStorage({ [CHAT_PANEL_STORAGE_KEY]: "{not json" }), FALLBACK), FALLBACK);

  // A non-object JSON value also restores the fallback.
  assert.deepEqual(loadPanelState(memoryStorage({ [CHAT_PANEL_STORAGE_KEY]: "[1,2,3]" }), FALLBACK), FALLBACK);

  // No storage (SSR / disabled) is a no-op, never a throw.
  assert.deepEqual(loadPanelState(undefined, FALLBACK), FALLBACK);
  assert.doesNotThrow(() => savePanelState(undefined, open));
});

// AC-M12-2: the persisted panel state is validated and clamped, so a corrupt or out-of-range value cannot break it.
test("AC-M12-2: the persisted panel state is validated and clamped on load", () => {
  // A junk shape falls back per field; a partial value keeps the valid fields.
  assert.deepEqual(
    loadPanelState(memoryStorage({ [CHAT_PANEL_STORAGE_KEY]: JSON.stringify({ open: "yes", width: "wide" }) }), FALLBACK),
    FALLBACK,
  );
  assert.deepEqual(
    loadPanelState(memoryStorage({ [CHAT_PANEL_STORAGE_KEY]: JSON.stringify({ open: true }) }), FALLBACK),
    { open: true, width: FALLBACK.width, height: FALLBACK.height },
  );

  // Out-of-range sizes are clamped to the bounds.
  assert.equal(normalisePanelState({ open: true, width: 5, height: 100000 }, FALLBACK).width, MIN_PANEL_WIDTH);
  assert.equal(normalisePanelState({ open: true, width: 5, height: 100000 }, FALLBACK).height, MAX_PANEL_HEIGHT);
  assert.equal(normalisePanelState({ open: false, width: 100000, height: 5 }, FALLBACK).width, MAX_PANEL_WIDTH);
  assert.equal(normalisePanelState({ open: false, width: 100000, height: 5 }, FALLBACK).height, MIN_PANEL_HEIGHT);

  // A non-finite size falls back to the default rather than persisting Infinity/NaN.
  const nonFinite = normalisePanelState({ open: false, width: Number.POSITIVE_INFINITY, height: Number.NaN }, FALLBACK);
  assert.equal(nonFinite.width, FALLBACK.width);
  assert.equal(nonFinite.height, FALLBACK.height);

  // Saving also clamps, so a stray size never lands out of range in storage.
  const storage = memoryStorage();
  savePanelState(storage, { open: true, width: 1, height: MAX_PANEL_HEIGHT + 1000 });
  assert.deepEqual(loadPanelState(storage, FALLBACK), {
    open: true,
    width: MIN_PANEL_WIDTH,
    height: MAX_PANEL_HEIGHT,
  });
});
