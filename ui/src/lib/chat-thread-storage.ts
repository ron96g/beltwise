// Client-side persistence for the in-site assistant thread (ADR-0110 §3). The MVP persistence is per-browser and
// unauthenticated: the AI-SDK messages are kept in the browser's local storage and rehydrated into the runtime on
// load, so a page refresh keeps the conversation. Server-side, recorded conversation persistence (a `Conversation`
// resource) stays deferred (ADR-0107 §6); when it lands, this module is the client seam.
//
// The helpers are pure over a `ThreadStorage` (a structural subset of `Storage`), so they are unit-testable without a
// browser, and they guard against SSR (no `window` on the server) and against a disabled/quota-full storage. The
// stored thread is **bounded** — the last `MAX_THREAD_MESSAGES` messages within a byte budget — and **validated** on
// load, so a corrupt or oversized value cannot break the chat or fill the origin's storage.

import type { UIMessage } from "ai";

/** The local-storage key the thread is persisted under. */
export const CHAT_THREAD_STORAGE_KEY = "factory.chat.thread";

/** The most recent messages kept when persisting; older turns are dropped. */
export const MAX_THREAD_MESSAGES = 50;

/** The byte budget for the persisted thread; older messages are dropped until the JSON fits. */
export const MAX_THREAD_BYTES = 128 * 1024;

/** The storage surface the helpers need (a structural subset of the DOM `Storage`). */
export interface ThreadStorage {
  getItem(key: string): string | null;
  setItem(key: string, value: string): void;
}

/** browserThreadStorage returns the browser's local storage, or undefined on the server or when it is unavailable. */
export function browserThreadStorage(): ThreadStorage | undefined {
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

/** isUIMessage is a minimal shape check: a message carries a string role and an array of parts. */
function isUIMessage(value: unknown): value is UIMessage {
  if (typeof value !== "object" || value === null) {
    return false;
  }
  const message = value as { role?: unknown; parts?: unknown };
  return typeof message.role === "string" && Array.isArray(message.parts);
}

/** byteLength is the UTF-8 size of a string (so the budget counts bytes, not characters). */
function byteLength(value: string): number {
  return new TextEncoder().encode(value).length;
}

/** loadThreadMessages reads the persisted thread, returning an empty list when absent, unreadable or malformed. */
export function loadThreadMessages(storage: ThreadStorage | undefined | null): UIMessage[] {
  if (!storage) {
    return [];
  }
  try {
    const raw = storage.getItem(CHAT_THREAD_STORAGE_KEY);
    if (!raw) {
      return [];
    }
    const parsed: unknown = JSON.parse(raw);
    if (!Array.isArray(parsed)) {
      return [];
    }
    // Drop anything that is not a well-formed message, and keep the newest window.
    return parsed.filter(isUIMessage).slice(-MAX_THREAD_MESSAGES);
  } catch {
    return [];
  }
}

/**
 * saveThreadMessages persists the thread, bounded to the newest `MAX_THREAD_MESSAGES` messages and the
 * `MAX_THREAD_BYTES` budget so it cannot grow without limit. A serialization or quota error is swallowed
 * (persistence is best-effort, never authority).
 */
export function saveThreadMessages(storage: ThreadStorage | undefined | null, messages: UIMessage[]): void {
  if (!storage) {
    return;
  }
  try {
    let bounded = messages.filter(isUIMessage).slice(-MAX_THREAD_MESSAGES);
    // Drop the oldest turns until the encoded thread fits the byte budget (always keep at least the newest message).
    while (bounded.length > 1 && byteLength(JSON.stringify(bounded)) > MAX_THREAD_BYTES) {
      bounded = bounded.slice(1);
    }
    storage.setItem(CHAT_THREAD_STORAGE_KEY, JSON.stringify(bounded));
  } catch {
    // ignore: a full quota or a disabled storage must not break the chat.
  }
}

/** clearThreadMessages forgets the persisted thread (a new chat). Errors are swallowed, as for saving. */
export function clearThreadMessages(storage: ThreadStorage | undefined | null): void {
  try {
    storage?.setItem(CHAT_THREAD_STORAGE_KEY, "[]");
  } catch {
    // ignore: persistence is best-effort.
  }
}
