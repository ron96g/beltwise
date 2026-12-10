# ADR-0145: Durable transcripts

- **Status:** Accepted
- **Date:** 2026-11-30
- **Builds on:** ADR-0080 §8 (observed vs reported), rule 14 (everything an agent does is recorded)

## Context

The control plane recorded every observed (model proxy, tool surface) and reported (data-plane events) interaction in
`transcript.NewMemory()`. A manager restart lost them all: live, the plan/design runs of `spectre-…-moiqe` show empty
transcripts, and M33's explanations have nothing to explain from. Rule 14 needs a record that survives.

## Decision

1. **Ports first (ISP).** `transcript.Writer` (`Observe`, `Report`) for the proxy, the tool surface and the AgentRun
   controller; `transcript.Reader` (`Entries(ctx, run)`) for the UI API; `Recorder` = both; `Store` = a `Recorder` that
   closes. A `Pruner` (retention) is a seam, not built.
2. **Adapters by registry (rule 4).** `transcript.Open(name, Config{Namespace, Path})`: `memory` (tests, throwaway
   runs) and `sqlite` (default). `postgres` is a documented seam: register an adapter, no core change.
3. **SQLite on a volume.** Pure-Go driver (`modernc.org/sqlite`, no cgo), WAL, busy timeout, one connection (writes are
   serialized in-process). Rows keyed `(namespace, run, source observed|reported, seq)` with an index by
   `(namespace, run)`; append-only (observed seq assigned in the insert, reported deduplicated by the runtime's seq);
   migrations are an ordered list in code tracked by `PRAGMA user_version`. One entry is bounded to 64 KiB with a
   `…[truncated N bytes]` marker. Content is stored verbatim: redaction is the writer's (the proxy summarises, the tool
   surface records arguments) and is never undone; no secret is introduced (rule 16).
4. **Flags / deployment.** `--transcript-store=memory|sqlite` (default `sqlite`), `--transcript-db` (default
   `/var/lib/factory/transcripts.db`; `make run` uses `./.data/transcripts.db`). Kustomize mounts a `factory-data`
   PersistentVolumeClaim (ReadWriteOnce, 1Gi) at `/var/lib/factory` (`fsGroup` for the nonroot manager). One writer:
   a single, leader-elected replica.

## Consequences

- A manager restart keeps every transcript; explanations (ADR-0144) have the observed record to work from.
- Multi-replica writers or HA need the `postgres` adapter.
