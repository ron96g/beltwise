# ADR-0152: See what is happening now

- **Status:** Accepted
- **Date:** 2026-11-30
- **Builds on:** ADR-0145 (the transcript store), ADR-0133 §4 (live updates), ADR-0103 (checks and evidence)

## Context

On `spectre-…-moiqe` the header said "Running | implement" while a readiness check downloaded a Go toolchain and
built; nothing showed what was happening. A check's output was stored only as evidence when it **finished**. A run's
reported events already reach the transcript while it runs (the AgentRun controller records them on every 2-second
poll), and the proxy records model calls live — but nothing in the console summarised it.

## Decision

1. **Activity, derived — no new kind.** The item detail gains `activity[]`: the item's live (not superseded)
   Pending/Running AgentRuns and CheckRuns with start time, and from the transcript store the model-call count and the
   latest entry (a run) or the latest output (a check); plus `staleAfterSeconds` (`--stale-after`, default 5m).
   Transcript entries carry their record time (`Entry.At`; sqlite's `at` column, the memory adapter's clock).
2. **Live check output.** `checks.Request.Live` is an `io.Writer` the executor streams the command's stdout/stderr to
   while it runs (bwrap: one serialized writer for both streams, the sandbox header first). The CheckRun controller
   appends it, redacted and bounded (1 MiB, then one marker), to the **transcript store** under
   `transcript.CheckLogKey(name)` through the existing `Writer` port; the evidence stays as before.
3. **`GET /api/v1/checkruns/{name}/log?after=<seq>`** (read-only, UI listener): the log after a sequence, a page bounded
   to 64 KiB, redacted on read, scoped to a CheckRun of the namespace (404), 405 for other methods; `done` once the
   check finished and the page reached the end.
4. **Console.** A **Now strip** under the header (client clock, re-read every 10s while something runs): "agent
   `developer` · step … · unit U1 · 6m 12s · 14 model calls · last: tool bash 20s ago", "check `controlplane/build` ·
   unit U1 · 4m 03s · last output 3s ago", "queued", "waiting for you: …", with **Watch live**; a silent running thing
   past the threshold shows "no output for 7m" in warning colour. Watch live on a run opens the run inspector in
   **follow mode** (transcript re-read every 2s, the view at its end, the current tool call highlighted, elapsed
   time); on a check, a **live log** drawer that appends new output (`?after=`) with a Follow toggle.
5. Secret masking is one package (`internal/redact`), now shared by the outbox and the live log (rule 20).

## Consequences

- A human sees what the item is doing and whether it is stuck, without reading resources.
- A check's output is stored twice (live log and evidence); the live log is bounded.
