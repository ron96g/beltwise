"use client";

// A small client hook that reports whether the console can reach the control plane's UI API (ADR-0108 §2). It drives
// the header's live indicator. It asks the console's own server-side health route (ADR-0109 §3), so the browser never
// talks to the control plane directly — the single read seam (ADR-0105) stays intact. It defaults to online so the
// first (server) paint shows a healthy console and a failed probe only flips it once the browser confirms it.

import { useEffect, useState } from "react";

export function useConsoleOnline(): boolean {
  const [online, setOnline] = useState(true);
  useEffect(() => {
    let cancelled = false;
    fetch("/api/health", { cache: "no-store" })
      .then((res) => res.json() as Promise<{ online?: boolean }>)
      .then((data) => {
        if (!cancelled) setOnline(Boolean(data.online));
      })
      .catch(() => {
        if (!cancelled) setOnline(false);
      });
    return () => {
      cancelled = true;
    };
  }, []);
  return online;
}
