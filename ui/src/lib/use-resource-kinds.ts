"use client";

import { useEffect, useState } from "react";

import type { BrowsableKind } from "./api";
import { CHANGE_EVENT } from "./live";

/**
 * useResourceKinds reads the browsable kinds' counts through the console's same-origin proxy (`/api/ui/...`, ADR-0109
 * §3), so the navbar shows a live badge per kind without the browser reaching the control plane directly. It re-reads
 * when the live-updates stream reports a change (ADR-0133 §4), never on an interval.
 */
export function useResourceKinds(): Record<string, number> {
  const [counts, setCounts] = useState<Record<string, number>>({});
  useEffect(() => {
    let cancelled = false;
    const load = () =>
      fetch("/api/ui/api/v1/resources", { cache: "no-store" })
        .then((res) => (res.ok ? (res.json() as Promise<BrowsableKind[]>) : []))
        .then((kinds) => {
          if (cancelled) return;
          const next: Record<string, number> = {};
          for (const kind of kinds) next[kind.kind] = kind.count;
          setCounts(next);
        })
        .catch(() => {});
    void load();
    let timer: ReturnType<typeof setTimeout> | undefined;
    const onChange = () => {
      clearTimeout(timer);
      timer = setTimeout(load, 500);
    };
    window.addEventListener(CHANGE_EVENT, onChange);
    return () => {
      cancelled = true;
      clearTimeout(timer);
      window.removeEventListener(CHANGE_EVENT, onChange);
    };
  }, []);
  return counts;
}
