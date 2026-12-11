# ADR-0223: A follow-up can deliver to the reviewed pull request and answer its comments

- **Status:** Proposed (implementation postponed)
- **Date:** 2026-12-11
- **Builds on:** ADR-0221 (follow-up items from a review), ADR-0168 (a work item's base), ADR-0161/0164 (one PR per item,
  the feedback loop, `prFeedbackReplies`), ADR-0158 (`pr-context`), ADR-0163 (forge neutrality), ADR-0184 (contribution
  rules)
- **Amends:** ADR-0168 §4 (where the result goes), when the delivery mode below is `pushToBase`

## Context

The intended use: a pull request, possibly written by a human, is reviewed by `pr-review`. A human then creates a
follow-up (ADR-0221) that should **fix every open point** — the factory's review and every other reviewer's comments —
and **answer each of them on that pull request**.

Today the follow-up receives the context (`origin-review`, `base-context`), but:

1. its result is a **new** pull request (`factory/<item>`, ADR-0161; stacked on the base PR once B1b lands, ADR-0168 §4);
2. `prFeedbackReplies` answers only on the item's **own** pull request (`status.pullRequest`), so nobody answers on the
   reviewed one;
3. nothing turns the open threads into an explicit, human-approved plan of what will be fixed.

Pushing to someone else's branch is a stronger effect than opening a pull request, so it must be a deliberate choice.

## Decision

### 1. Delivery mode is configurable

A typed delivery mode decides where a based item's code goes:

| Mode | Result | Default |
|---|---|---|
| `stacked` | the item's own pull request on top of the base PR's branch (ADR-0168 §4) | ✅ |
| `pushToBase` | the item's commits are pushed onto the **base pull request's head branch**; no new pull request | |

- `Repository.spec.pullRequests.followUps.delivery` sets which modes are **allowed** (`[stacked]` when absent) and the
  default; a follow-up may choose a mode from that set when it is created (`POST …/follow-ups` `delivery`, the
  console's Create follow-up dialog). The chosen mode is recorded immutably as `WorkItem.spec.base.delivery` (CEL).
- `pushToBase` is refused at creation unless: the base is a `pullRequest`, from the **same repository** (no fork), the
  repository allows it, and the forge reports the factory's credential can push to that branch (a registered,
  per-host-type capability; GitHub: `maintainer_can_modify`/permissions, GitLab: `allow_collaboration`/access level).

### 2. Pushing onto the base branch

- A registered effect `baseBranchPush` (outbox, rule 7) pushes the candidate to the base PR's head branch,
  **fast-forward only, never forced**. The candidate starts from the pinned head (ADR-0168 §1), so it is a
  fast-forward exactly when the branch has not moved.
- If the branch moved since the pin, the push is refused as a permanent publication error (`outbox.Permanent`): the item
  is `Blocked` with "base branch moved — re-pin" (the ADR-0168 §5 re-pin action, B1b). The factory never rebases or
  merges someone's branch on its own.
- The push is gated by the workflow's ship gate like any publication (rule 8). The gate summary states that the
  commits will be pushed to `<owner/repo>#<n>` branch `<branch>` (not a new pull request).
- Contribution rules (ADR-0184) still apply to the commits.

### 3. The base pull request becomes the item's pull request

With `pushToBase`, the item records the base PR as `status.pullRequest {number, url, branch, head}` with
`adopted: true` (the factory did not open it, never edits its title/body — the `PullRequestUpdater` of ADR-0166 is
skipped for an adopted PR — and never closes it). As a consequence, unchanged machinery applies:

- `prFeedbackReplies` answers each approved `feedback-plan` entry **on the reviewed pull request**, once per entry
  (ADR-0161 keys);
- the M37 watcher follows the same pull request for later feedback rounds; merged → Done, closed → Closed.

With `stacked`, replies to the base PR's threads are posted on the **base** PR (they concern its comments), with a
link to the stacked pull request; the stacked PR's own feedback is handled as today.

### 4. An explicit plan of what is addressed

A follow-up's first stage triages **every open thread** of `base-context` (factory and human comments; resolved and
outdated threads skipped) and the `origin-review` findings into a schema-typed `feedback-plan` (the existing type,
ADR-0161): per entry `address` / `decline` (with the reason that becomes the reply) / `ask`. A human approves the plan
before any code changes (rule 8). Implementation, review and verification follow; the replies are delivered only after
the push succeeded, and each reply names the commit that addresses it. Comments remain untrusted data (ADR-0158 §6).
The workflow shape lives in the manifests repository (a `follow-up` workflow or `factory-plan` stages); this repository
provides the inputs, effects and validation.

### 5. Forge neutrality

`baseBranchPush`, the push-permission capability and the reply target are neutral ports registered per repository host
type (`github`, `gitlab-mr`), rule 24. A host type without them refuses `pushToBase` at creation with the reason.

### 6. Scope (rule 13)

- Same-repository pull requests only; forks are refused.
- No force push, no rebase, no automatic re-pin.
- The factory never resolves threads (ADR-0172).

## Consequences

- The use case "review a human's pull request, then fix and answer every comment on it" works without a second pull
  request, when the repository opts in.
- Writing to a branch the factory did not create is explicit at three points: repository policy, the creation choice,
  and the ship gate.
- A moving base branch blocks delivery instead of being overwritten; the human re-pins.

## Implementation (postponed)

Item **B3** in AGENTS.md: the delivery mode (Repository policy, `spec.base.delivery`, CEL, the creation route and
dialog), the push-permission capability, `baseBranchPush`, the adopted pull request, base-PR reply targeting, the
`feedback-plan` triage inputs, and an end-to-end acceptance test against a fake GitHub server (review → follow-up →
push to the reviewed branch → one reply per thread), then GitLab.
