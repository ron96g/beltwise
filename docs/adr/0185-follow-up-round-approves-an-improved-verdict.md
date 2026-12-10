# ADR-0185: A follow-up round posts an approval when its verdict improves

- **Status:** Proposed
- **Date:** 2026-12-03
- **Amends (when accepted):** ADR-0172 §5 ("a round with only reactions and replies posts no review") and §6
- **Builds on:** ADR-0094 §5 (verdict → review event), ADR-0129 (`prReview` effect), ADR-0163 (neutral review events,
  rule 24), ADR-0165 (a review on the factory's own pull request posts as a comment), ADR-0162 (Done means published),
  rules 7, 8, 14, 24

## Context

`pr-review` posts its first review with the verdict mapped to a review event: `accepted` → approve,
`partially-accepted` / `rejected` → request changes. Follow-up rounds (ADR-0172) answer the author's replies with
reactions and replies, and post a review **only when the round raises new findings**
(`publish.Review.BuildAll`).

So when the author fixes everything and the follow-up round's verdict becomes `accepted`, the human approves that
round in the console and only 👍 reactions reach the forge. The factory's earlier **changes requested** review stays
in force, and the pull request stays blocked by the factory. The human has to go to the forge and approve by hand,
even though they have just approved exactly that verdict at the factory's gate. (Seen on
`controlplane-pull-requests-889`: round 10 posted CHANGES_REQUESTED; round 13 was `accepted`, approved, and only
reacted.)

## Decision

### 1. An improved verdict posts a review, even without new findings

A follow-up round posts a review when **either** it raises new findings (unchanged) **or** its review event differs
from the **standing event**: the event of the factory's newest delivered review on this pull request. In particular,
`request-changes` → `approve` posts an approval.

The standing event is read from the control plane's **own records**: the newest delivered `publish-pr-review`
outbox message of the item (its payload's `event`, and `factoryDowngrade` from its result). It is never taken from the
agent's report or from the forge's review list. If no review was delivered, nothing is standing and the round's
verdict applies as in an initial round.

Only a change in the **event** posts. `rejected` → `partially-accepted` still requests changes, so it posts nothing
new beyond findings. A worsened verdict without new findings (`accepted` → `partially-accepted`) is out of scope
here: it still posts nothing. A worsened verdict with new findings already requests changes through the existing
path.

### 2. What the approval says

The review is short, built by factory code from the approved report:

- the verdict first (as in every factory review), then the report's summary;
- a line referencing the review it supersedes (the delivered message's forge link);
- the addressed threads by count;
- the factory review marker (ADR-0158), so later `pr-context` snapshots attribute it to the factory.

There are no inline comments: the findings were handled through the threads. `commitId` is the item's pinned
revision (`spec.revision`, re-pinned to the head the round reviewed, ADR-0172 §1), so the approval is for the code
that was actually reviewed.

### 3. Consistency is refused at publish, not trusted

`publish_artifact` refuses a follow-up `pr-review-report` with verdict `accepted` while any thread in the round has
verdict `follow-up`: the factory cannot approve while asking for more. `hand-over` threads are allowed (the human
decides at the gate) but the gate lists them next to the approval notice.

### 4. The human gate says it will approve

The approval is posted only after the `follow-up-review` human gate approves (rule 8, unchanged). The gate summary
states the effect: **"Approving posts an approval on the pull request (supersedes the factory's changes requested
review)"** whenever §1 applies. The workflow gains a gate criterion: "An approval of the pull request is earned: every
blocking finding is addressed". Rejecting the gate posts nothing, as today. An `ApprovalPolicy` (ADR-0180) on this
gate must not auto-approve a round that would post an approval. The policy evaluator treats `posts-approval` as a
signal that fails closed until a policy explicitly allows it.

### 5. Neutral, idempotent, per forge

The review uses the existing message key (`<stage>-prreview-0-publish-r<round>`), so it is posted once per round
(rule 7). Each forge translates the neutral `approve` event (ADR-0163): GitHub submits an `APPROVE` review (a newer
review by the same user supersedes their earlier changes requested). GitLab approves the merge request and adds the
note. On the factory token user's own pull request it posts as a comment with the downgrade recorded (ADR-0165). A
refused approval is a permanent publication error that blocks the item with a readable reason (ADR-0162).

### 6. Implementation (P3)

- `publish.Review.BuildAll`: compute the standing event from the item's delivered review messages (a narrow
  `StandingReview` reader port, ISP) and build the review when the event differs or findings exist.
- `pr-review-report` follow-up validation: `accepted` with a `follow-up` thread is refused with a repair error.
- `GateSummary` gains the effect notice; `workflows/pr-review.yaml` gains the criterion.
- Approval-policy signal `posts-approval` (fails closed).
- Acceptance tests `AC-P3-<n>` against a fake GitHub and a fake GitLab: improved verdict → one approval; repeated
  reconcile → still one; unchanged event → none; `accepted` + `follow-up` refused; own pull request → comment.

## Consequences

- When the author has addressed everything, the human approves once in the console and the forge shows the factory's
  approval. They no longer have to go to the forge.
- The factory can now **approve** a pull request after a follow-up round. That is still a human decision at the gate,
  shown explicitly, and never an agent's say-so.
- A worsened verdict without new findings still leaves the earlier approval standing. A later ADR can decide whether the
  factory should withdraw it (request changes or dismiss).
