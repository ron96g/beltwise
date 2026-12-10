# ADR-0110: The assistant works (streaming proxy, resizable panel, persisted thread)

- **Status:** Accepted
- **Date:** 2026-11-28
- **Extends:** ADR-0107 (the in-site assistant), ADR-0109 (browser acceptance), ADR-0080 §4 (the model proxy)

## Context

The in-site assistant shipped (M8) but does not answer: the **model proxy** buffers the upstream and always writes
`application/json`, so a streaming client (the Vercel AI SDK) fails with *"Response stream ended without a finish
reason"*. The panel also cannot be resized in both dimensions (a regression from a header-overlap fix), and the thread
is lost on a page refresh (ADR-0107 §6 deferred persistence). This increment makes the assistant actually work.

## Decision

### 1. The model proxy streams the upstream response

`proxy.Upstream` becomes a **streaming** port: it forwards a model-shaped request and writes the provider's response to
an `io.Writer`, returning the **content type** — the proxy no longer buffers or hardcodes JSON. A real provider's SSE
passes through; the demo's `FakeUpstream` produces a small SSE stream, so the console answers without a provider key.
The proxy stays strictly model-shaped and token-verified (ADR-0080 §4); the observed record is unchanged.

### 2. The assistant panel is resizable in both dimensions

The floating panel is resizable **width and height** (a corner handle), opens **larger** by default, and is **capped**
so it never grows under the `AppShell` header: the header cannot intercept its close control (a browser test asserts
the close control is clickable at maximum size).

### 3. The thread survives a refresh

The conversation is **persisted client-side** (browser storage) and restored on load, so a page refresh keeps the
thread. This is the **MVP** persistence: it is per-browser and unauthenticated. **Server-side, recorded conversation
persistence** (a `Conversation` resource) stays deferred (ADR-0107 §6); when it lands, the client adapter is the seam.

### 4. Deferred (seams, not decisions)

Server-side conversation persistence, thread list/branching, and attachments remain deferred. M11 fixes the assistant;
it adds no authority (rule 8) and no provider key in the UI (rule 17).

## Consequences

- The assistant answers end to end, through the proxy, with the model path recorded as before.
- The panel is usable (bigger, two-axis resize) and the conversation survives a reload.
- The proxy's streaming port is the correct shape for any provider; the demo works without a key.

## Alternatives considered

- **Buffer the stream in the proxy.** Rejected: it breaks streaming and latency, and the SDK requires a stream.
- **Persist server-side now.** Deferred: a `Conversation` resource is a larger change (ADR-0107 §6).
- **Fixed-size panel.** Rejected: the user needs a larger, resizable panel.
