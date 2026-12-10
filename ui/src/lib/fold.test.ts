import assert from "node:assert/strict";
import test from "node:test";

import { foldKey, readFold, stageDefaultOpen, writeFold } from "./fold.ts";

function memory() {
  const m = new Map<string, string>();
  return { getItem: (k: string) => m.get(k) ?? null, setItem: (k: string, v: string) => void m.set(k, v) };
}

test("fold state round-trips per item and card, with a default", () => {
  const s = memory();
  const key = foldKey("item-1", "runs");
  assert.equal(readFold(s, key, true), true);
  writeFold(s, key, false);
  assert.equal(readFold(s, key, true), false);
  assert.equal(readFold(s, foldKey("item-2", "runs"), true), true);
  assert.equal(readFold(undefined, key, false), false);
});

test("completed stages fold by default, the active stage expands", () => {
  assert.equal(stageDefaultOpen("done"), false);
  assert.equal(stageDefaultOpen("active"), true);
  assert.equal(stageDefaultOpen("waiting-at-gate"), true);
});
