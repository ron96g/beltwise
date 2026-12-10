"use client";

// useDataPlane reads the data-plane backend the control plane runs with (`fake` or `bwrap`, ADR-0133 §7) through the
// console's same-origin seam. The answer is fixed for the control plane's lifetime, so it is read once per page load and
// shared by every caller.

import { useEffect, useState } from "react";

let cached: Promise<string | undefined> | undefined;

function load(): Promise<string | undefined> {
  cached ??= fetch("/api/ui/api/v1/status", { cache: "no-store" })
    .then((res) => (res.ok ? (res.json() as Promise<{ dataPlane?: { backend?: string } }>) : {}))
    .then((s) => (s as { dataPlane?: { backend?: string } }).dataPlane?.backend)
    .catch(() => {
      cached = undefined;
      return undefined;
    });
  return cached;
}

export function useDataPlane(): string | undefined {
  const [backend, setBackend] = useState<string | undefined>();
  useEffect(() => {
    let cancelled = false;
    void load().then((b) => {
      if (!cancelled) setBackend(b);
    });
    return () => {
      cancelled = true;
    };
  }, []);
  return backend;
}
