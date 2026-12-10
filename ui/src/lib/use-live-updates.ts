"use client";

// The shell's live connection (ADR-0194 §6, ADR-0133 §4): one EventSource for the whole console, following the current
// pathname (narrowed to the item on an item page). A change re-broadcasts CHANGE_EVENT and re-runs the page's server
// read (`router.refresh()`), coalesced; a dropped stream reconnects with backoff. A pause lasts for the browser session.

import { useRouter } from "next/navigation";
import { useCallback, useEffect, useRef, useState } from "react";

import { CHANGE_EVENT, LIVE_PAUSED_KEY, backoffMs, eventsPath, parseChange, streamItem, type LiveState } from "./live";

export function useLiveUpdates(pathname: string | null | undefined): { state: LiveState; toggle: () => void } {
  const router = useRouter();
  const [enabled, setEnabled] = useState(true);
  const [state, setState] = useState<LiveState>("connecting");
  const pending = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
  const item = streamItem(pathname);

  useEffect(() => {
    if (window.sessionStorage.getItem(LIVE_PAUSED_KEY) === "1") setEnabled(false);
  }, []);

  useEffect(() => {
    if (!enabled) {
      setState("paused");
      return;
    }
    let source: EventSource | undefined;
    let retry: ReturnType<typeof setTimeout> | undefined;
    let attempt = 0;
    let closed = false;
    const connect = () => {
      if (closed) return;
      setState("connecting");
      source = new EventSource(eventsPath(item));
      source.addEventListener("ready", () => {
        attempt = 0;
        setState("live");
      });
      source.addEventListener("change", (event) => {
        const change = parseChange((event as MessageEvent<string>).data);
        if (!change) return;
        window.dispatchEvent(new CustomEvent(CHANGE_EVENT, { detail: change }));
        // Coalesce a burst of changes (a reconcile touches several children) into one re-fetch.
        clearTimeout(pending.current);
        pending.current = setTimeout(() => router.refresh(), 150);
      });
      source.onerror = () => {
        source?.close();
        if (closed) return;
        setState("connecting");
        retry = setTimeout(connect, backoffMs(attempt++));
      };
    };
    connect();
    return () => {
      closed = true;
      source?.close();
      clearTimeout(retry);
      clearTimeout(pending.current);
    };
  }, [enabled, item, router]);

  const toggle = useCallback(() => {
    setEnabled((on) => {
      const next = !on;
      if (next) window.sessionStorage.removeItem(LIVE_PAUSED_KEY);
      else window.sessionStorage.setItem(LIVE_PAUSED_KEY, "1");
      return next;
    });
  }, []);
  return { state, toggle };
}
