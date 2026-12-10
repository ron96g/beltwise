# ADR-0174: One data root per cluster — the factory's on-disk state does not depend on the checkout

- **Status:** Accepted — item C26
- **Date:** 2026-12-02
- **Builds on:** ADR-0127 (a later run starts from the item's candidate commit, located in a factory mirror),
  ADR-0145 (durable transcripts, the `factory-data` volume), ADR-0151 (per-profile caches), ADR-0161 (the
  `pullRequest` effect pushes the candidate from the mirror), rules 6, 14, 20, 22
- **Amends:** ADR-0145 §4 (the local default of `--transcript-db`, and what the `factory-data` volume holds)

## Context

The control plane keeps state on disk that the cluster's resources point at but do not contain:

| State | Flag | Referenced by |
|---|---|---|
| bare mirrors holding exported commits | `--ingest-root` | `AgentRun.status.candidateCommit`, `WorkItem` candidate, the `pullRequest` effect's `BranchPusher`, check executor, run checkout |
| pinned workspaces | `--workspaces-root` | `Workspace` |
| run sessions | `--sessions-root` | `AgentRun` (bwrap backend) |
| transcripts | `--transcript-db` | every run's observed/reported record |
| per-profile caches and tools | `--cache-root` | `SandboxProfile` (rebuildable) |

The roots are derived from **where the manager was started**, not from the cluster whose resources reference them:

- `controlplane/Makefile` sets `DATA_ROOT ?= $(abspath $(CURDIR)/../.data)` and
  `TRANSCRIPT_DB ?= $(CURDIR)/.data/transcripts.db`, so every checkout or worktree has its own, empty state.
- `cmd/main.go` defaults `--ingest-root`, `--workspaces-root` and `--sessions-root` to `os.TempDir()`. The deployment
  (`config/manager/manager.yaml`) sets only `--transcript-db` and `--cache-root` onto the `factory-data` volume, so in a
  cluster the mirrors live in the container's tmp and are lost on every pod restart. With `readOnlyRootFilesystem: true`,
  they may not be writable at all.
- No root is created or checked at startup. A missing root shows up only later, when a reconciler first needs it.

Live failure: a manager started from the worktree `/tmp/opencode/sf-run` tried to publish an item whose candidate had
been ingested by an earlier manager started from the main checkout. The item blocked with
`push factory/spectre-…-moiqe: read the factory mirror root /tmp/opencode/sf-run/.data/mirrors: open …: no such file or
directory`. The commit still existed in `~/…/software-factory-v2/.data/mirrors`, and the cluster still referenced it.
Earlier transcripts were also invisible to the new manager, because they were in the other checkout's
`transcripts.db`.

This state belongs to the **cluster**: the resources reference it, and it must survive a restart, a worktree switch
and a cleared `/tmp`. It must not belong to the source checkout of the binary.

## Decision

1. **One data root.** A single `--data-root` flag (env `FACTORY_DATA_ROOT`) owns the factory's durable state, with a
   fixed layout:

   ```
   <data-root>/
     mirrors/          bare mirrors (ingest)
     workspaces/       pinned workspaces
     sessions/         run sessions (bwrap)
     cache/            per-profile caches and tools (rebuildable)
     transcripts.db    the sqlite transcript store
     factory-services.sock
   ```

   `--ingest-root`, `--workspaces-root`, `--sessions-root`, `--cache-root` and `--transcript-db` stay as overrides. Each
   defaults to its path under `--data-root`, and none defaults to `os.TempDir()` any more. The composition root derives
   the paths, and no core package reads the flag.

2. **In a cluster: the volume.** `--data-root` defaults to `/var/lib/factory`, the `factory-data` mount. The
   deployment passes only `--data-root`, so the mirrors, workspaces and sessions now persist with the transcripts.
   ADR-0145's single-writer constraint (one leader-elected replica, ReadWriteOnce) now covers all of them.

3. **Locally: keyed by the cluster, not the checkout.** `make run` / `make run-bwrap` default
   `DATA_ROOT ?= $${XDG_STATE_HOME:-$$HOME/.local/state}/software-factory/<kube-context>`, where `<kube-context>` is
   the current `kubectl config current-context`, reduced to a safe path segment. Every worktree that targets the same
   cluster shares one state. Different clusters (kind, a test cluster) never mix their mirrors. `DATA_ROOT=…` still
   overrides it. The checkout-relative `.data/` directories are no longer written.

4. **Fail fast at startup.** Before the manager starts, the composition root creates each root (`0700`), checks
   that it is writable, and logs the resolved paths once (`Using factory data root`, with each sub-path). A root that
   cannot be created or written stops the manager. A broken state location must not surface later as a blocked
   item.

5. **Clear errors at the point of use.** `ingest.Locate` distinguishes two cases. A missing root reports
   "the factory mirror root ROOT does not exist (started with a different `--data-root`?)". A commit not found in any
   mirror reports "candidate commit C is not in any factory mirror under ROOT". The message names the root, so an
   operator can see a mismatch from the item's blocked message (ADR-0165). This is still a permanent publication error
   (ADR-0162): retrying does not create the commit.

6. **Migration.** The change does not move data automatically. An operator who wants to keep existing local state moves
   `<checkout>/.data/{mirrors,workspaces,sessions,cache}` and `<checkout>/controlplane/.data/transcripts.db` into the
   new root once. `make migrate-data-root` (copy, never delete) does this. Items that block on a missing commit can be
   restarted (M24) to produce a new candidate.

7. **Not decided here (seam).** Recording the data root's identity on a resource is left for later, for example a
   `factory-data-id` file whose UUID is stamped on `AgentRun.status`, so a commit from a different root is detected
   before publish. Moving the mirrors off the filesystem (pushing candidates to the forge or an in-cluster git server) is
   also left for later.

```mermaid
flowchart LR
  subgraph Before
    A[worktree A make run] --> DA[A/.data/mirrors]
    B[worktree B make run] --> DB[B/.data/mirrors]
    P[pod] --> T[os.TempDir mirrors]
  end
  subgraph After
    A2[worktree A make run] --> R[state/software-factory/ctx]
    B2[worktree B make run] --> R
    P2[pod] --> V[(factory-data volume)]
  end
```

## Consequences

- Switching worktrees, clearing `/tmp` or restarting the pod no longer cuts the cluster's resources off from their
  commits, workspaces and transcripts.
- The `factory-data` claim now holds git mirrors and workspaces, so its 1Gi default is too small. Size it for the
  repositories in use. Garbage collection of mirrors and sessions of deleted items is still not built. Its absence is
  more visible now that state persists, so it is noted as a follow-up.
- Two managers against the same cluster from two worktrees now share one root. That is correct, because leader
  election already allows only one active manager per cluster. A non-leader manager must not write to the root, and it
  does not, since every writer is a reconciler or a leader-only runnable.
- The startup check adds one failure mode at boot, and it removes a class of failures that otherwise appear mid-run.

## Acceptance (C26)

- **AC-C26-1:** with only `--data-root` set, the manager resolves every state path under it, and none under
  `os.TempDir()`.
- **AC-C26-2:** an explicit per-path flag overrides its derived default.
- **AC-C26-3:** an uncreatable or unwritable root stops startup with an error that names the path.
- **AC-C26-4:** `ingest.Locate` reports a missing root and an absent commit with distinct messages that name the root.
- **AC-C26-5:** two managers started from different working directories with the same `--data-root` see the same
  mirrors (a commit ingested by one is located by the other).
- **AC-C26-6:** the kustomize deployment passes `--data-root=/var/lib/factory` and mounts `factory-data` there, and
  sets no per-path flag.
- **AC-C26-7:** the services socket is opened only when the data-plane backend needs it (`bwrap`) or `--services-socket`
  is set explicitly; its default stays `<data-root>/factory-services.sock`.
- **AC-C26-8:** a services socket path over the unix limit (108 bytes with the terminator) stops startup with an error
  naming the path.

## Refinement: the services socket only when used

The first cut defaulted `--services-socket` to `<data-root>/factory-services.sock` unconditionally, so the manager
opened a unix socket with the fake backend and in the cluster, where no sandbox can reach it. The socket exists for the
`bwrap` sandbox (no network), so the composition root opens it only for that backend or an explicit flag. A deep
`--data-root` can push the path past the unix limit, which is now a clear startup error rather than a later listen
failure.
