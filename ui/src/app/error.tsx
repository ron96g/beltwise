"use client";

// The console's error boundary: a failed read (the control plane is down, a 5xx, a timeout) renders this instead of
// Next's default page, with the upstream reason and a way to retry. The message is announced (role="alert") because a
// failure is critical, unlike a plain not-found.

import { ErrorNotice } from "../components/ErrorNotice";
import { ApiError } from "../lib/api";

// The console's error boundary: a failed read (the control plane is down, a 5xx, a timeout) renders this instead of
// Next's default page, with the upstream reason and a way to retry. The message is announced (role="alert") because a
// failure is critical, unlike a plain not-found. Next does not guarantee an Error object here (it can pass null, and a
// thrown non-Error has no message), so the message is read defensively.
export default function Error({ error, reset }: { error?: (Error & { digest?: string }) | null; reset: () => void }) {
  const status = error instanceof ApiError ? ` (${error.status})` : "";
  const reason = typeof error?.message === "string" && error.message.trim() !== "" ? error.message : "an unexpected error";
  return (
    <ErrorNotice
      announce
      title="Something went wrong"
      message={`The console could not read the factory${status}: ${reason}`}
      onRetry={reset}
    />
  );
}
