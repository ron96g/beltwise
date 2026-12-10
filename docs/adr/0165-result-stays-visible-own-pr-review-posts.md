# ADR-0165: The result stays visible; a review on your own pull request still posts

- **Status:** Accepted
- **Date:** 2026-12-01
- **Builds on:** ADR-0094 §5 (the `prReview` effect), ADR-0135 (Action required, `GateSummary.reviews`), ADR-0137
  (the artifact renderer registry), ADR-0140 (select to give feedback or ask), ADR-0161 §7 / ADR-0162 (a permanent
  publication error blocks the item), ADR-0163 (forge neutrality)

## Context

A `pr-review` item (controlplane-pull-requests-883) was approved at `review-verdict`; `publish-review`'s `prReview`
effect then failed for good with GitHub's 422 `Review Can not request changes on your own pull request` — the factory's
token user authored the pull request (there is no service account yet). Blocking the item was correct (ADR-0162), but
the console made the result look lost and misled the human:

- The report, the explanation and the findings were shown inline only in **Action required** while the gate was open;
  once it was approved they were reachable only behind a folded stage card and a folded phase artifact.
- The blocked item said "waiting for you: answers or a restart" and "Your answer to the open clarification" although no
  Clarification was open, and its message was GitHub's raw JSON.
- A review the factory can never post on its own pull request is a permanent failure, though the review itself is fine.

## Decision

1. **A Result section.** Once a live Approval **approved** a gate, the artifacts that gate covered are the item's
   result: the console shows them in a **Result** card, **unfolded**, between Action required and the phase row —
   while it publishes, when it is Done and when it is Blocked after the gate. Which artifacts form the result is
   derived from data the API already serves: the furthest approved gate's `GateSummary.reviews` (the same list Action
   required renders while the gate is open), newest artifact per type, the gate's **last** type first (the stage's
   final output — for `pr-review` the `pr-review-report` before the `pr-explanation`). There is no new workflow field
   and no switch on workflow names (rules 4, 13): a workflow chooses its result by what its human gate covers. An item
   with no approved reviewed gate shows no Result. The artifacts render through the M26 renderer registry inside the
   selection layer, so inline feedback and select-to-ask work on them. Each delivered or failed publication shows as a
   badge, including how it was posted (§3).
2. **A clear Blocked state.** A connector's refused write is an error whose **first line is readable** — the forge's own
   error texts (`GitHub refused the pull request review #883 on o/r (HTTP 422): Review Can not request changes on your
   own pull request`) — and whose following line keeps the raw response. The engine's blocked message carries only that
   first line and names the stage to restart (`— fix the cause, then restart from "publish-review"`); the raw error
   stays on the `OutboxMessage` (`status.lastError`, redacted as before). The console derives the blocked state purely
   (`lib/blocked.ts`) from data it already has: an **open Clarification** of the current stage → "answer the open
   questions"; a **failed publication** → `Publication failed: <first line>` with the remedy "Fix the cause, then
   restart from “<stage>”" and the raw details behind a toggle; otherwise the item message's first line. A
   clarification or answers are mentioned **only** when one is open. The reason is formed in the control plane (the
   connector knows the forge's error shape; core and the console stay forge-neutral) and only *picked* in the UI,
   which keeps the derivation testable without a new API field.
3. **Own pull request fallback.** Inside the GitHub connector (rule 24 — the neutral `ReviewRequest.Event` stays the
   factory's vocabulary): before posting an `APPROVE` or `REQUEST_CHANGES` review the connector compares the token's
   user (`GET /user`) with the pull request's author; when they match it posts the **same review as a `COMMENT`** —
   identical inline findings and findings outside the diff — with a body that first states the verdict and that the
   event was downgraded because the reviewer authored the pull request. When the comparison cannot be made, GitHub's
   422 "…your own pull request" refusal is the fallback trigger (posted once more as a `COMMENT`). The delivery result
   records `factoryDowngrade {requestedEvent, postedEvent: COMMENT, reason: own-pull-request}`, the message is
   Delivered and the item becomes Done. The console shows "posted as a comment (own pull request)" on the publication,
   so the change of event is never silent. A review on someone else's pull request is unchanged.

```mermaid
flowchart TD
  A["prReview: APPROVE or REQUEST_CHANGES"] --> B{"token user = PR author?"}
  B -- yes --> C["post as COMMENT, verdict stated in body"]
  B -- "no / unknown" --> D["post with the requested event"]
  D -- "422 own pull request" --> C
  D -- ok --> E["Delivered"]
  C --> F["Delivered + factoryDowngrade recorded"]
  D -- "other 4xx" --> G["Failed: item Blocked, readable reason, restart from the stage"]
```

4. **Restart reuses the approved result.** Restarting a blocked item from its publishing stage re-enters that stage
   only: the earlier stages' runs and artifacts and the decided Approval are kept (ADR-0133 §1), so the approved
   report is published again without re-running `analyze` or asking for approval (proven by AC-C23-5).

## Consequences

- A human always sees what the factory produced past its gate, and why a blocked item is blocked, in plain words.
- The factory can review its own pull requests until a service account exists; the verdict is still stated, and the
  downgrade is visible and recorded.
- A GitLab connector (F2) implements the same fallback in its own connector if its forge has the restriction.
- The "first line is the readable reason" convention applies to every connector's refused write.
