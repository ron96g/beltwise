# ADR-0124: Readiness-check identities are validated against the item's repositories

- **Status:** Accepted
- **Date:** 2026-11-29
- **Extends:** ADR-0114 (units), ADR-0118 (context loading), ADR-0121 (the intent artifact), ADR-0103 (checks)

## Context

A Unit's obligations name their readiness checks as `<repository>/<check>` identities (ADR-0114 §3). The engine creates a
`CheckRun` with `repositoryRef` = the identity's repository and `check` = its check name (ADR-0103), which the `CheckRun`
controller resolves to the `Repository` definition's `spec.checks`.

Live, the item reached `implement`: its Unit U1 run **succeeded** and produced a real commit, but its readiness check
failed because the planner's `units-of-work` manifest named the check **`factory-demo-service/test`** — the repository's
git/package name — while the `Repository` **CR** is named **`factory-demo`**. The engine created a `CheckRun` with
`repositoryRef: factory-demo-service`, which failed to resolve (`Repository "factory-demo-service" not found`). The agent
had **invented** a repository name from the URL/`package.json`; nothing told it the resource name, and nothing validated
the name it wrote.

Two gaps:

1. The run is not told the item's repositories, so the agent cannot know the **resource name** to use in a check
   identity. The primary repository reaches the data plane only as the `FACTORY_REPOSITORY` environment value, which the
   real OpenCode host never surfaces to the agent, and the other repositories are not delivered at all.
2. `units.ParseUnitManifest` validated the manifest's obligations **structurally** (ids, dependencies, criterion
   coverage) but never checked that a readiness-check identity names a repository the item has (or a check that
   repository declares). An invented name therefore survived until a Unit's readiness check could not resolve — far from
   the planner that produced it.

## Decision

### 1. The run is told the item's repositories

The run job carries `repositories` — the item's **Repository CR names** (the run's seeds), in order — so the agent knows
the exact name to use as the `<repository>` part of a check identity. Consistent with ADR-0121, it travels as **context**
(a run-job field), never as a shared prompt: the data plane writes it as `.factory/repositories.json` and names the
repositories in the run's prompt index, so the agent reads the name rather than inventing one.

### 2. The manifest's check identities are validated against the item's repositories

The engine builds a **readiness-check allowlist** from the item's repositories — each `repository/check` whose repository
is one of the item's `Repository` CRs and whose check that repository's `spec.checks` declares — and passes it into the
pure `units.ParseUnitManifest`, exactly as the criterion-coverage rule is passed in. A check identity that names an
unknown repository (or a check the repository does not declare) is a **clear validation error** that names the allowed
repositories, so the planner's output is repaired early instead of a Unit failing at readiness time. The parser stays
pure; the engine (which resolves the repositories from the API server, rule 22) supplies the allowlist.

This implements part of ADR-0114 §5's named seam ("an allowlist of permitted readiness checks").

## Consequences

- The agent can name the item's repositories correctly, and a manifest that invents one is rejected with the allowed
  names — the failure moves from a Unit's readiness check to the manifest that produced it.
- The `Repository` resource name is the identity everywhere (the workspace, the check, the manifest), with no second,
  derived name.
- The pure parser gains one argument (the allowlist); its zero value keeps it usable without the item's repositories
  (the UI API's read-only derivation, a unit test).

## Alternatives considered

- **Put the repository name in the run's prompt as a fact.** Rejected: the manifest is still unvalidated, so an agent
  could invent a name anyway; validation is what makes the name correct.
- **Resolve the repository by its git URL or `package.json` name.** Rejected: the `Repository` **CR name** is the
  identity the engine and the checks use; a derived name is exactly the bug.
- **Validate only the repository (not the check).** Rejected as insufficient: a check the repository does not declare
  fails the same way at readiness time, so the allowlist covers both.
