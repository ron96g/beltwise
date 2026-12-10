"use client";

import { timeAgo } from "../lib/time";

/** TimeAgo renders a relative time; the server and the browser render it at different instants, so a one-second
 * difference is expected and must not fail hydration. */
export function TimeAgo({ iso, prefix = "" }: { iso?: string; prefix?: string }) {
  const text = timeAgo(iso);
  return text ? <span suppressHydrationWarning>{prefix + text}</span> : null;
}
