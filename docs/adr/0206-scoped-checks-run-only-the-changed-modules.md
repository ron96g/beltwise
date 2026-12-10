# ADR-0206: Scoped checks run only on the changed modules

- **Status:** Accepted
- **Date:** 2026-12-07
- **Amends:** ADR-0155 §1, §2 (the `affected` tier and the `replace` edges)

## Context

ADR-0155 gave scoped checks two tiers: a Unit's readiness ran the **changed** modules, every other check (verification,
preparation) the **affected** ones — the changed modules plus their transitive dependents through in-repository
`replace` edges. On `controlplane` (a Go monorepo) a verify-stage `unit-tests` CheckRun widened one changed module to
seven and ran `make test` (fmt, vet, `gotestsum -race`, coverage) in each; under gVisor it ran for a long time and died
with exit 128. The factory's checks are fast evidence for its gates; the full dependent matrix is what the pull
request's CI already runs on every change.

## Decision

1. **One tier.** `scope.Resolve` returns `full`, `changed` or `none`. The `affected` mode, `TierAffected`, the dependents
   walk and `Graph.Deps` are removed. Every scoped check runs only the modules owning the changed paths; dependents are
   the pull request CI's job. The fail-closed rules (shared/unowned path, single module, error → full; non-build only →
   none; every module → full) are unchanged.
2. **No dependency edges.** The `go-modules` detector no longer reads `go.mod` (no `replace` parsing); it still discovers
   units from the file list and folds a module without a `Makefile` into its parent. `Source.Read` stays for future
   detectors that need content.
3. **`verification.minScope: full` is kept** and widens every check that is not a Unit's readiness check to full. A
   repository that wants full evidence before its gates still has it, explicitly; Units stay fast. This is the one
   remaining use of `CheckRun.spec.scopeTier`: `changed` marks a readiness check.
4. **Compatibility, no CRD break.** `CheckRun.spec.scopeTier` keeps its enum `changed;affected`; `affected` is deprecated
   and treated like the default. `Repository.spec.verification.minScope: affected` stays valid and has no effect. Old
   CheckRuns may still record `status.scope.mode: affected`; the console's scope chip keeps a colour for it.

## Consequences

- A check on a module other modules depend on may pass while a dependent breaks; that is caught by the pull request's
  CI, not by the factory's gates. Repositories that cannot accept that set `minScope: full`.
- Follow-up in the manifests repository: drop `minScope: affected` where it is set (a no-op now) and any wording that
  says verification covers dependents.
