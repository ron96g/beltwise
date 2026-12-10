# ADR-0100: Proof-based verification

- **Status:** Accepted
- **Date:** 2026-11-28
- **Deciders:** project owner
- **Refines:** the definition of done in `AGENTS.md` §7

## Context

v1 kept acceptance tests (`web/src/acceptance/*.acceptance.test.ts`, one per acceptance criterion) but nothing bound a
*criterion* to its test: a feature could be marked done with unit tests that assert the implementation rather than the
design, and nothing forced an agent to demonstrate that what it built does what was asked. With a two-plane
architecture and a network boundary, "it compiles and the unit tests pass" is not evidence that the boundary works.

## Decision

**Every implemented feature is specified by numbered acceptance criteria, proven by named acceptance tests, and the
agent must show the proof.**

1. **Criteria first.** Before implementing an item, write its acceptance criteria as `AC-<item>-<n>` in
   `acceptance/criteria.yaml`, each a single, testable statement about observable behaviour. A criterion is the
   contract; the implementation is one way to satisfy it.
2. **An acceptance test per criterion.** Each criterion has at least one acceptance test that exercises the **public
   surface** (a CRD's controller behaviour, the API, the boundary) and is named after the criterion —
   `TestAC_M1_1_…` (Go) or `AC-M1-1: …` (TypeScript). Unit tests are necessary but not sufficient.
3. **`verified` means proven.** A criterion is `verified` only when its test exists and passes. `pending` is honest and
   allowed; a milestone cannot close with `pending` criteria.
4. **The agent must prove it.** Running the acceptance tests is part of the work, and the evidence — the command, its
   result, and the criterion mapping — goes into the change summary. A feature without a passing acceptance test is not
   done.
5. **Enforcement is machine-checkable.** `python tools/acceptance.py --check` validates the registry (every `verified`
   criterion names an existing test; no orphan tests; `--strict` requires a `done` milestone to be fully verified) and
   runs in CI. The `architecture-reviewer` checks the proof at the gate.

Acceptance tests live in `controlplane/test/acceptance/`, `dataplane/test/acceptance/`, and — for the boundary —
cross-plane tests that drive the real control plane against the real data plane.

## Consequences

- Features cost more up front: criteria and tests are written before (or with) the code.
- The criteria are the reviewable contract; the reviewer can reject an implementation that passes its own tests but not
  the criteria.
- A milestone has a definition of done that is checkable, not a matter of opinion.
- Criteria are additive and historical: `pending` → `verified`, never deleted, so the registry records what was proven.

## Alternatives considered

- **Unit tests only.** Rejected: they assert the implementation, not the design; they cannot prove the boundary.
- **Reviewer judgement only.** Rejected: not machine-checkable and not reproducible.
- **Coverage thresholds.** Rejected: coverage measures lines executed, not behaviour proven.
