# ADR-0183: Implementer latitude: declared deviations and plan amendments

- **Status:** Proposed (low priority; a reminder, no milestone item yet)
- **Date:** 2026-12-03
- **Amends (when accepted):** ADR-0114 (Units, `unit-result`), ADR-0153 (code review assesses obligations), ADR-0156
  (loops), ADR-0179 (review loops redo named Units)
- **Builds on:** rule 8 (AI proposes, humans approve), rule 14 (everything recorded)

## Context

The `implement` stage has a lot of freedom in **how** it delivers a Unit (files, structure, tests, tooling), but very
little in **what** it delivers. A human approves scope at the plan gate as a `units-of-work` manifest. The developer
is told to deliver its Unit's obligations, not to start later Units, and not to touch unrelated code.
`unit-result` holds one entry per obligation. Readiness checks gate the Unit, and code review checks the candidate
against the plan.

Nothing technical enforces the scope, but the instructions do, and they leave no sanctioned channel for what the
agent discovers while it implements:

- **A missing prerequisite** (a refactor or helper no Unit covers) is either done silently, which is invisible to
  review, or reported as `blocked`, which spends a loop attempt.
- **A wrong or impossible obligation** can only end `partial`/`blocked`. After `maxAttempts` the item is `Blocked`,
  even when the right fix is to change the plan.
- **A better approach** (merge or split Units, meet an obligation differently) cannot be proposed.
- **An adjacent fix** (a bug or test gap nearby) can only become a follow-up issue (`issue-proposal`).

The risk is that a plan fixed upfront slows the factory down more than it protects scope.

## Decision (proposed)

Allow freedom in **what** the agent changes, bounded by the spec's acceptance criteria (the intent) rather than by
the Unit's exact obligations. Every change beyond the obligations must be **declared** and seen by a reviewer.

1. **Declared deviations.** The next version of `unit-result` gains an optional `deviations[]`:
   `{kind: prerequisite | incidental-fix | approach-change | obligation-reinterpreted, files[], reason, criteria[]}`.
   The agent may make such changes; it must declare them. Publish validates the shape and that the criteria exist.
2. **Review assesses every deviation.** `code-review-report` gets `deviations[]` with a verdict for each one
   (`accepted` / `rejected` + reason), and publish refuses a report that skips one (same mechanism as manual
   obligations, ADR-0153). A rejected deviation is a blocking finding naming its Unit (ADR-0179). The PR's Reviewer
   checklist lists the deviations, so a human sees the extra scope.
3. **Plan amendments instead of dead ends.** The developer may publish a typed `plan-amendment` (add, split, merge
   or drop Units, or change an obligation, with reasons) and end with an `amend-plan` outcome. The item loops back to
   `plan` with the amendment as an input, and the planner produces a revised manifest. The existing human plan gate
   approves it, so a scope change still needs a human. Bounded by a loop like any other.
4. **Instructions.** `agents/developer.md` and `skills/test-driven-development.md` replace "don't touch unrelated
   code" with "change what the criteria need; declare anything beyond your Unit's obligations as a deviation; propose
   a plan amendment when the plan itself is wrong."

Unchanged: Units still run in order (the ledger and readiness checks depend on it). Delivered obligations are never
removed silently. No deviation bypasses a human gate.

## Consequences

- The agent can do what the change actually needs without spending loop attempts, and the extra scope stays visible
  and reviewed instead of hidden.
- Review gets more work (one verdict per deviation), and scope can grow over many small accepted deviations. A
  later approval policy (ADR-0180) or path-scope signal (ADR-0182) may cap it.
- The open questions are left for when this item is picked up: whether deviations may touch repositories outside
  the plan, a size limit per deviation, and whether `amend-plan` may skip the review step.
