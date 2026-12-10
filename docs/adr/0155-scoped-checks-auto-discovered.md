# ADR-0155: Readiness checks run only on the modules a change affects (auto-discovered)

- **Status:** Accepted (amended by ADR-0206: the `affected` tier is removed)
- **Date:** 2026-11-30
- **Reshapes for v2:** v1 ADR-0061 (scoped checks) and ADR-0089 (module scope from the base commit)

## Context

v2 declared `Repository.spec.moduleScope` and `checks.*.scoped` but never read them, so `controlplane`'s `build` and
`unit-tests` ran `make build-all`/`make test-all` over ~45 Go modules for a one-file change (~16 min).

## Decision

1. **A port, ecosystem-agnostic rules** (`internal/scope`): from the changed paths (`git diff --name-only base..candidate`
   through the hardened git) and the repository policy, `Resolve` returns `{mode: full | changed | affected | none,
   modules[{name, path}], reason}`. It fails closed: the policy says `none`, nothing detected / a single module, an
   error, a path under `sharedPaths` or a path no module owns → **full**; only non-build paths (or nothing) changed →
   **none**; otherwise the owning modules (**changed**) or plus their transitive dependents (**affected**, a fixed
   point so cycles end); every module → full.
2. **Auto-discovery by a registry of detectors** (rule 4; first match wins), from the **base commit's** file list
   (`git ls-tree`, data only). MVP: `go-modules` (≥2 `go.mod`). Dependencies are each `go.mod`'s in-repository
   `replace` edges, parsed from the base commit's blob with `golang.org/x/mod/modfile` (size-capped, never executed,
   never the candidate's copy). npm/pnpm workspaces, nx, gradle, cargo and a graph file are seams. **No match → one
   module → always full** — the normal repository needs no configuration.
3. **Runnable units fold**: a module is its own unit only when its directory has a `Makefile` (presence from the file
   list, content never read); otherwise it folds into its nearest ancestor module (no ancestor → its own unit). On the
   real `controlplane` this yields 32 units (the repository's `module-graph.json` lists 27: it also folds
   `admin/api`/`organization/api`, which have Makefiles, and excludes `tools/*`); `affected(spectre)` = {spectre,
   rover, rover-server}, as the repository's own graph says.
4. **Policy on the Repository CR (typed, all optional)**: `moduleScope.type` (auto | go-modules | none), `sharedPaths`,
   `nonBuildPaths` (replaces the defaults `docs/**`, root `*.md`, `LICENSES/**`), `extraNonBuildPaths` (extends them);
   `moduleScope.graph` is deprecated and ignored; `verification.minScope` (affected | full).
5. **A check opts in** with `scoped: true`. It gets `FACTORY_SCOPE`, `FACTORY_MODULES` and `FACTORY_MODULE_PATHS`. A
   narrowed scope runs `scopedCommand` (the module lists are then never empty); full runs `command` — so an empty
   module list can never mean "nothing". Mode **none** records the check **passed, not applicable**, with the reason,
   without running it: a skipped verdict would need every gate and the Unit ledger to learn a new state, while
   nothing it builds changed — there is nothing to verify, and readiness must not block.
6. **Tiers**: a Unit's readiness check (`CheckRun.spec.scopeTier: changed`, set by the engine) → changed modules; every
   other check (verification, preparation) → affected, or full with `minScope: full`. The baseline is the item's pinned
   base (its Workspace's `baseCommit`). A CheckRun belongs to one gate (deterministic per stage), so a narrower check is
   never reused for a wider gate — coverage holds by construction.
7. **Evidence and console**: `=== scope: changed [spectre] — <reason> ===` in the evidence header;
   `CheckRun.status.scope {mode, modules, reason}` (recorded before the run); a scope chip on checks and in the Now strip.

## Consequences

- A one-module change in `controlplane` builds and tests that module (readiness) and its dependents (verification).
- A repository without a module structure behaves exactly as before.
