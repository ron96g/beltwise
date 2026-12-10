// Unit test for the client-side thread persistence helpers (ADR-0110 §3, ADR-0100). The acceptance proof for
// AC-M11-3 is the browser spec (test/e2e/assistant.spec.ts); this is the fast, hermetic companion.
import assert from "node:assert/strict";
import test from "node:test";

import {
  CHAT_THREAD_STORAGE_KEY,
  MAX_THREAD_MESSAGES,
  clearThreadMessages,
  loadThreadMessages,
  saveThreadMessages,
  type ThreadStorage,
} from "../../src/lib/chat-thread-storage.ts";

/** A tiny in-memory ThreadStorage. */
function memoryStorage(seed: Record<string, string> = {}): ThreadStorage {
  const map = new Map(Object.entries(seed));
  return {
    getItem: (key) => map.get(key) ?? null,
    setItem: (key, value) => void map.set(key, value),
  };
}

/** A well-formed user message with a text part. */
function message(id: string, text: string) {
  return { id, role: "user", parts: [{ type: "text", text }] };
}

// AC-M11-3: the chat thread survives a page reload: the conversation is restored after a refresh.
test("AC-M11-3: the thread round-trips through storage and tolerates a missing or corrupt value", () => {
  const storage = memoryStorage();
  const messages = [
    { id: "m1", role: "user", parts: [{ type: "text", text: "hello" }] },
    { id: "m2", role: "assistant", parts: [{ type: "text", text: "hi there" }] },
  ] as never;

  // Empty storage restores nothing.
  assert.deepEqual(loadThreadMessages(storage), []);

  // A saved thread is restored verbatim (a reload reads what the last turn wrote).
  saveThreadMessages(storage, messages);
  assert.deepEqual(loadThreadMessages(storage), messages);

  // A corrupt value restores an empty thread rather than throwing.
  const corrupt = memoryStorage({ [CHAT_THREAD_STORAGE_KEY]: "{not json" });
  assert.deepEqual(loadThreadMessages(corrupt), []);

  // A non-array JSON value also restores an empty thread.
  const wrongShape = memoryStorage({ [CHAT_THREAD_STORAGE_KEY]: '{"role":"user"}' });
  assert.deepEqual(loadThreadMessages(wrongShape), []);

  // No storage (SSR / disabled) is a no-op, never a throw.
  assert.deepEqual(loadThreadMessages(undefined), []);
  assert.doesNotThrow(() => saveThreadMessages(undefined, messages));
});

// AC-M11-3: the persisted thread is bounded and validated, so it cannot grow without limit or restore garbage.
test("AC-M11-3: the persisted thread is capped and validated on load", () => {
  // Unvalidated entries are dropped on load (a blind cast would have restored them).
  const junk = memoryStorage({
    [CHAT_THREAD_STORAGE_KEY]: JSON.stringify([message("m1", "keep"), { role: 7 }, null, { parts: [] }, "nope"]),
  });
  assert.deepEqual(loadThreadMessages(junk), [message("m1", "keep")]);

  // The stored thread keeps only the newest window of messages.
  const storage = memoryStorage();
  const many = Array.from({ length: MAX_THREAD_MESSAGES + 20 }, (_, i) => message(`m${i}`, `turn ${i}`));
  saveThreadMessages(storage, many as never);
  const restored = loadThreadMessages(storage);
  assert.equal(restored.length, MAX_THREAD_MESSAGES);
  assert.equal(restored[0]!.id, "m20"); // the oldest 20 were dropped
  assert.equal(restored.at(-1)!.id, `m${MAX_THREAD_MESSAGES + 19}`);

  // A single oversized message still fits the budget by dropping older turns (never the newest).
  const big = memoryStorage();
  const huge = Array.from({ length: 30 }, (_, i) => message(`b${i}`, "x".repeat(20_000)));
  saveThreadMessages(big, huge as never);
  const bigRestored = loadThreadMessages(big);
  assert.ok(bigRestored.length >= 1 && bigRestored.length < huge.length);
  assert.equal(bigRestored.at(-1)!.id, "b29");
});

// AC-M31-13: a new chat forgets the persisted thread.
test("AC-M31-13: clearThreadMessages forgets the persisted thread", () => {
  const storage = memoryStorage();
  saveThreadMessages(storage, [message("m1", "hello")] as never);
  assert.equal(loadThreadMessages(storage).length, 1);
  clearThreadMessages(storage);
  assert.deepEqual(loadThreadMessages(storage), []);
  clearThreadMessages(null);
});
