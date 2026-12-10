# ADR-0153: No human stop per Unit; manual obligations go to code review and the pull request

- **Status:** Accepted
- **Date:** 2026-11-30
- **Supersedes in part:** ADR-0147 §4 (the per-Unit review Approval) and §5 (its console); keeps ADR-0147 §1–§3

## Context

C11 made a Unit with manual obligations wait, after its checks, for a per-Unit Approval. Live on `spectre-…-moiqe`
the item sat at "review unit U1" ("U1-O1: manager.yaml resource values") and the human only saw a commit hash. The
console is deliberately not a code viewer: code is reviewed in the GitHub pull request / GitLab merge request, after
the plan and the design were approved. A stop per Unit adds no value there.

## Decision

1. **A Unit is ready when its readiness checks pass.** The per-Unit review Approval, its re-attempt naming, the
   `awaiting-review` state, the review state in the ledger and the Action required unit review are removed.
   `Approval.spec.unit` is deprecated and ignored (kept so stored objects decode); the engine **supersedes** any such
   Approval (labelled, never decided), so an item waiting on one continues on its next reconcile.
2. **Manual obligations keep their meaning** (`manual: {reviewFocus, review}` and the validation plan's `manualReview`,
   schemas and publish validation unchanged) and are verified **at code review and in the pull request**:
   - the factory-plan `code-review` step now produces a structured `code-review-report` (v2, adds
     `obligations[{unit, obligation, verdict: met | not-met | cannot-tell, evidence, note}]`); its run receives a
     `review-obligations` input (each manual obligation, its manual review and the criteria it covers), and
     `publish_artifact` refuses a report that leaves one unassessed or assesses an unknown one (the C11 validator
     registry);
   - the `pullRequest` effect's body gets a **Reviewer checklist**: one unchecked task per manual obligation with its
     review focus, the criteria, the AI review's verdict and evidence, and the human decisions from the ledger.
3. **A change summary without code.** When a run's export is ingested, the AgentRun controller records
   `status.change` from the factory mirror: `git diff --numstat -z base..head` through the hardened git (no content
   read) → files, lines added/deleted, the paths (≤200). The UI API exposes it on runs and Units; the Unit row and
   the stage card show "3 files · +24 −8" with the paths on hover.
4. Docs, skills (validation-planning, code-review) and the reviewer agent say where manual obligations are verified.

## Consequences

- Construction never waits for a human per Unit; the human reviews the code once, in the pull request, with a
  checklist of what no check could prove.
