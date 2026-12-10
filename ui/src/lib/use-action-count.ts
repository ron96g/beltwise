"use client";

// useActionCount counts the work items waiting for a human (ADR-0135 §1) through the same-origin seam, re-reading on a
// live change notice (ADR-0133 §4), never on an interval.

import { useEffect, useState } from "react";

import { countNeedsHuman } from "./action";
import type { ItemSummary } from "./api";
import { CHANGE_EVENT } from "./live";

export function useActionCount(): number | undefined {
  const [count, setCount] = useState<number | undefined>();
  useEffect(() => {
    let cancelled = false;
    const load = () =>
      fetch("/api/ui/api/v1/workitems", { cache: "no-store" })
        .then((res) => (res.ok ? (res.json() as Promise<ItemSummary[]>) : []))
        .then((items) => {
          if (!cancelled) setCount(countNeedsHuman(items));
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
  return count;
}
