# ADR-0151: Readiness checks can build

- **Status:** Accepted
- **Date:** 2026-11-30
- **Amends:** ADR-0103 §2 / ADR-0080 §6 (the check sandbox's candidate mount), ADR-0126 (the toolchain environment)

## Context

On `spectre-…-moiqe` the `controlplane/build` readiness check failed: `go: module cache not found: neither GOMODCACHE
nor GOPATH is set` and `mkdir: cannot create directory '/candidate/admin/bin': Read-only file system`. The check
sandbox bound the candidate checkout read-only, gave the command only `PATH` and the profile's `env` (no HOME, no Go
caches), and always unshared the network — so no Go (or npm) build could run, whatever the profile declared.

## Decision

1. **The throwaway checkout is writable.** ADR-0080 §6's intent is that a check can never change the **candidate
   commit**. The checkout is a per-check worktree materialized from the factory mirror and discarded afterwards; the
   mirror (the commit) is never mounted. A writable copy therefore keeps the intent; `/` stays read-only, `/tmp` is a
   tmpfs and `HOME`/`TMPDIR` point at it.
2. **Persistent per-profile caches.** `SandboxProfile.spec.caches: [{name, env}]` (typed CRD; `name` a directory name,
   `env` an env var). Each is bound writable from the factory-owned `--cache-root/<profile>/<name>` at
   `/cache/<name>` and its env var is set to that path; every sandbox of the profile shares it. `go-build`: `gomod →
   GOMODCACHE`, `gobuild → GOCACHE`, `gopath → GOPATH`; `node-build`: `npm → NPM_CONFIG_CACHE`. The cache root lives on
   the factory data volume (`/var/lib/factory/cache`, PVC raised to 20Gi; `make run`: `./.data/cache`).
3. **Network per the profile, honestly.** bwrap cannot enforce a host allowlist. `none` (or unset) keeps
   `--unshare-net`. `allowlist`/`open` with `acceptWeakerIsolation` shares the host network namespace (with the host's
   resolver files) — the allowlist is **not enforced locally**; a cluster backend enforces it (NetworkPolicy). Without
   `acceptWeakerIsolation` the sandbox gets no network.
4. **One mapping for checks and runs.** `backend.Apply(profile, cacheRoot, allowNetwork)` maps a profile to mounts,
   env (home, profile env, cache vars) and network; the check executor and the agent run sandbox both use it, so their
   environments do not diverge. The **agent run sandbox gets no network** (`allowNetwork=false`): the agent reaches
   the factory only over its socket — a build it runs uses the shared caches the checks fill.
5. **Evidence.** A check's log starts with `=== sandbox: network=…; caches=… ===`, so a failure caused by the sandbox is
   visible next to the command's output.

Rule 18 holds: workload code runs only inside the sandbox; the factory never reads the workload's configuration.

## Consequences

- Go and npm builds run in readiness checks; module downloads are cached across checks of a profile.
- Locally, an allowlist profile's checks can reach any host; this is the weaker isolation the profile accepted.
