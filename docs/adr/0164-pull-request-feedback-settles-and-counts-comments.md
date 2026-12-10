# ADR-0164: Pull request feedback settles, counts commenting reviews, and takes what triage read

- **Status:** Accepted
- **Date:** 2026-12-01
- **Amends:** ADR-0161 §3 (what starts a feedback round, the seen marks)
- **Builds on:** ADR-0158 (`pr-context`), ADR-0163 (forge neutrality)

## Context

Under ADR-0161 only a human's *changes-requested* review or unresolved thread started a feedback round, and the watcher
took the seen high-water marks from what it saw at detection. In practice a reviewer submitted a plain *commenting*
review with a body (telekom/controlplane#905, review 6132940262) and nothing happened. A burst of comments seconds apart
could also start a round on the first comment, and feedback landing between detection and the triage snapshot was read
by triage yet still newer than the marks, so it would start a second round.

## Decision

1. **What counts.** A human's review counts when its neutral verdict is `request-changes`, or `comment` with a
   non-empty (trimmed) body. An `approve` never counts; an empty commenting review that only wraps inline comments is
   covered by its threads. The factory's marked reviews and bots never count. Reviews carry a **neutral verdict**
   (`approve` / `request-changes` / `comment`, `source.PRReview.Verdict`), translated by the connector (GitHub:
   `APPROVED` / `CHANGES_REQUESTED` / `COMMENTED`); core never matches a forge's state string (rule 24).
2. **Settle window.** A round starts only when there is new human feedback **and** none newer arrived for the watch
   gate's quiet period: `GateSpec.settleSeconds` (typed, 0–86400, default 120, only on a watch gate — the compiler
   refuses it elsewhere). The window runs from the newest new feedback's time (a review's submission, the newest human
   comment of a new thread), so each comment restarts it and a burst is one round. The watcher reports
   `Observation.RequeueAfter` (the window's remainder) and the engine requeues at the earlier of it and the watch
   interval — it never sleeps. The item says `new feedback on #<n> — waiting 2m for the reviewer to finish`.
3. **A round takes what triage read.** At detection the watcher sets the marks to the detection snapshot's newest ids and
   records `status.pullRequest.feedbackRound` = the round the feedback route's stage will run in. When the item is back
   at the watch gate, before looking for new feedback, the watcher raises the marks to the newest review/thread ids of
   every **live** (not restart-superseded) `pr-context` artifact of that stage from that round on, then clears
   `feedbackRound`. Only the WorkItem controller writes it (rule 5), in the same status write as the routing decision.
   Marks only ever rise, so the same feedback never starts two rounds. A rejected triage re-runs in a later round and
   its newer snapshot counts; a restart that supersedes the triage drops its snapshot, so feedback only it read starts a
   round again (it was not handled). Later snapshots of the round (e.g. `address-feedback`'s) do not count.
4. **In-flight feedback waits.** Feedback during a round does not interrupt it: the watcher only runs at the watch gate,
   so it starts the next round after the next ship, under the same settle window.
5. Reviewers are asked to batch with the forge's "Start a review" (one review = one round).

## Consequences

- An item waiting before this change has no `feedbackRound`, so its marks are unchanged; an existing commenting review
  newer than them (e.g. #905's 6132940262) starts a round on the first observation after deploy, with no wait (its
  submission is older than the window).
- One more `List` of the item's artifacts per observation after a round, once.
- Proven by AC-M37-21..25.
