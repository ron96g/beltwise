"use client";

// The last-resort boundary: it replaces the root layout, so it renders its own <html>/<body> and cannot rely on the
// app's providers or stylesheets. It stays plain and inline-styled on purpose.

export default function GlobalError({
  error,
  reset,
}: {
  error?: (Error & { digest?: string }) | null;
  reset: () => void;
}) {
  const reason = typeof error?.message === "string" && error.message.trim() !== "" ? error.message : "an unexpected error";
  return (
    <html lang="en">
      <body style={{ fontFamily: "system-ui, sans-serif", margin: "2rem", colorScheme: "light dark" }}>
        <main>
          <h1 tabIndex={-1}>Something went wrong</h1>
          <p role="alert">The console failed to load: {reason}</p>
          <button type="button" onClick={reset}>
            Try again
          </button>
        </main>
      </body>
    </html>
  );
}
