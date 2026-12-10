// Acceptance tests for the console's error handling (C33). A missing item or resource and a failed read render a
// readable view, never Next's default error page, and the same-origin proxy keeps the upstream status and message.
// Registry: acceptance/criteria.yaml (AC-C33-1 .. AC-C33-4).
import assert from "node:assert/strict";
import test from "node:test";
import { createElement as h } from "react";

import { GET } from "../../src/app/api/ui/[...path]/route.ts";
import AppError from "../../src/app/error.tsx";
import { ErrorNotice } from "../../src/components/ErrorNotice.tsx";
import { ApiError, getItem } from "../../src/lib/api.ts";
import { renderInProvider } from "./support.ts";

/** withFetch swaps global fetch for one canned response, restoring it afterwards. */
async function withFetch<T>(res: Response, run: () => Promise<T>): Promise<T> {
  const real = globalThis.fetch;
  globalThis.fetch = (async () => res) as typeof fetch;
  try {
    return await run();
  } finally {
    globalThis.fetch = real;
  }
}

// AC-C33-1: a 404 from the UI API is an ApiError carrying the status and the upstream message, so a caller can tell a
// missing item (show the not-found view) from a failure (show the error view).
test("AC-C33-1: a non-2xx UI API answer is an ApiError with the status and the upstream message", async () => {
  const notFound = await withFetch(
    new Response(JSON.stringify({ error: "not found" }), { status: 404, headers: { "content-type": "application/json" } }),
    () => getItem("gone", "http://api").then(
      () => assert.fail("expected a rejection"),
      (err: unknown) => err,
    ),
  );
  assert.ok(notFound instanceof ApiError);
  assert.equal((notFound as ApiError).status, 404);
  assert.equal((notFound as ApiError).message, "not found");

  const plain = await withFetch(new Response("the control plane is unavailable\n", { status: 500 }), () =>
    getItem("boom", "http://api").then(
      () => assert.fail("expected a rejection"),
      (err: unknown) => err,
    ),
  );
  assert.ok(plain instanceof ApiError);
  assert.equal((plain as ApiError).status, 500);
  assert.equal((plain as ApiError).message, "the control plane is unavailable");
});

// AC-C33-2: the same-origin proxy forwards the upstream status and message unchanged, so a browser-side read or write
// can show why it failed rather than a bare 502.
test("AC-C33-2: the same-origin proxy keeps the upstream status and message", async () => {
  const real = globalThis.fetch;
  globalThis.fetch = (async () =>
    new Response(JSON.stringify({ error: "the control plane is unavailable" }), {
      status: 500,
      headers: { "content-type": "application/json" },
    })) as typeof fetch;
  try {
    const path = ["api", "v1", "workitems", "boom"];
    const res = await GET(new Request("http://console/api/ui/api/v1/workitems/boom"), { params: Promise.resolve({ path }) });
    assert.equal(res.status, 500);
    assert.match(await res.text(), /the control plane is unavailable/);
  } finally {
    globalThis.fetch = real;
  }
});

// AC-C33-3: the error view renders a focused heading, the reason, a Try again action and a way back, and announces
// itself (role="alert") because a failure is critical.
test("AC-C33-3: the error view shows the reason, retries and a way back, and announces itself", async () => {
  let retried = 0;
  const html = renderInProvider(
    h(ErrorNotice, {
      announce: true,
      title: "Something went wrong",
      message: "The console could not read the factory (500): the control plane is unavailable",
      onRetry: () => {
        retried += 1;
      },
    }),
  );
  assert.match(html, /<h1[^>]*>Something went wrong<\/h1>/);
  assert.match(html, /tabindex="-1"/);
  assert.match(html, /role="alert"/);
  assert.match(html, /the control plane is unavailable/);
  assert.match(html, />Try again</);
  assert.match(html, /href="\/"/);
  assert.equal(retried, 0);
});

// AC-C33-4: the not-found view is a plain page (no alert announcement) with a heading and a link back, so a deleted
// item or resource reads as "not found", not as an error.
test("AC-C33-4: the not-found view is a plain page with a heading and a link back", async () => {
  const html = renderInProvider(
    h(ErrorNotice, { title: "Not found", message: "This page does not exist. The work item may have been deleted." }),
  );
  assert.match(html, /<h1[^>]*>Not found<\/h1>/);
  assert.match(html, /may have been deleted/);
  assert.doesNotMatch(html, /role="alert"/);
  assert.match(html, /href="\/"/);
});

// AC-C33-7: the error boundary renders whatever Next hands it — including no error at all (Next passes null) or a
// thrown non-Error — instead of throwing a TypeError while reading `error.message`.
test("AC-C33-7: the error boundary survives a null or non-Error error", async () => {
  const nullError = renderInProvider(h(AppError, { error: null, reset: () => {} }));
  assert.match(nullError, /Something went wrong/);
  assert.match(nullError, /an unexpected error/);
  assert.match(nullError, />Try again</);

  const nonError = renderInProvider(h(AppError, { error: { message: undefined } as unknown as Error, reset: () => {} }));
  assert.match(nonError, /an unexpected error/);

  const real = renderInProvider(h(AppError, { error: new ApiError(500, "the control plane is unavailable"), reset: () => {} }));
  assert.match(real, /\(500\): the control plane is unavailable/);
});
