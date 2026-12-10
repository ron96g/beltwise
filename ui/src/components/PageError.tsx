// PageError renders the console's error view for a page whose read failed, on the server. A server component that
// throws loses its message on the way to a client error boundary (Next replaces it with a digest), so a data-reading
// page renders this itself and keeps the upstream reason. Unexpected errors still reach app/error.tsx.

import { ApiError } from "../lib/api";
import { ErrorNotice } from "./ErrorNotice";

export function PageError({ error, retryHref }: { error: unknown; retryHref: string }) {
  const status = error instanceof ApiError ? ` (${error.status})` : "";
  const message = error instanceof Error ? error.message : String(error);
  return (
    <ErrorNotice
      announce
      title="Something went wrong"
      message={`The console could not read the factory${status}: ${message}`}
      retryHref={retryHref}
    />
  );
}
