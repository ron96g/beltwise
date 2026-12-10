# ADR-0147: Unit obligations are valid at planning, and some are verified by a human

- **Status:** Accepted — Amended by ADR-0150 (the `{id, manual: true}` check variant is gone) — Superseded in part by ADR-0153 (§4–§5: no per-Unit review)
- **Date:** 2026-11-30
- **Builds on:** ADR-0114 (Units, readiness checks, the completeness barrier), ADR-0113 (`publish_artifact`),
  ADR-0135 (the human decides an Approval; a reject reason reaches the redo)

## Context

`spectre-…-moiqe` failed at `implement`: obligation `O1` named `controlplane/manual-review`, which the repository does
not declare. The plan passed spec-review and two human gates first, because the manifest was only validated when the
engine entered the Unit stage, the planner was never told which checks exist, and "a human looks at it" had no way to
be expressed except by inventing a check.

## Decision

1. **Validate at publish, with the engine's rules.** `publish_artifact` runs registered per-type validators
   (`ArtifactPublisher.Validators`, rule 4; wired in `cmd`): `units-of-work` is parsed by `units.ParseUnitManifest`
   against `units.BuildAllowlist` — the same builder the engine now uses (no duplicate) — and `validation-plan`'s named
   checks (criteria, checks, preflight, units) must be declared or be one of its manual reviews. A violation is
   `{accepted: false, violations, declaredChecks: {repo: [repo/check…]}, repair}`; nothing is recorded.
2. **Tell the planner what exists.** A run that produces `units-of-work` or `validation-plan` receives a
   `readiness-checks` input: each repository's declared `repository/check`, its command's first line and what it proves
   (`Repository.spec.checks[].description`, new, optional). The planner agent and the validation-planning skill say
   obligations name declared checks or are manual.
3. **Manual obligations.** An obligation has `checks` **or** `manual: { reviewFocus, review? }` (schema `oneOf`,
   parser enforces). `review` names the validation plan's `manualReview` entry; the cross-reference is validated at
   publish when the same run's other artifact exists (either order). The validation plan may also list a manual review
   as a `{id, manual: true}` check entry (the shape the live planner produced).
4. **A per-Unit review.** After a Unit attempt's checks pass, a Unit with manual obligations gets an `Approval`
   (`<attempt run>-review`, `spec.unit`, criteria = `<obligation>: <reviewFocus>`); the item is `AwaitingApproval`.
   Approve → the Unit is ready (the ledger's `Attempt.Review`; the barrier counts it). Reject with a reason → a new
   attempt (`…-r<round>-a<n>`, its own readiness checks) whose run receives the reason as a `gate-decision` input.
   Stage-gate lookups ignore Unit reviews; restart supersedes them like any approval; the round resets attempt names.
5. **Console.** Action required shows a Unit review: the Unit, its check outcomes, the review focus as criteria, the
   attempt's `unit-result`, and what approve/reject do. The Units ledger reports `awaiting-review` and each manual
   obligation's review state.

## Consequences

- An invented check is refused while the planner can still fix it, never at `implement` after the gates.
- `spectre-…-moiqe` recovers by a restart from `plan`: the planner is told the declared checks and may make the
  manual-review obligations manual.
