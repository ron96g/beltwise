# ADR-0173: Allowed feedback bots — an allowlisted bot's review starts a pull request feedback round

- **Status:** Accepted — implemented as item C25
- **Date:** 2026-12-02
- **Builds on:** ADR-0161/0164 (pull request feedback rounds, the `pull-request-feedback` watcher, seen marks, the
  settle window), ADR-0158 (factory-marked posts), ADR-0115 (`Repository` is a definition CRD), ADR-0163 (forge
  neutrality), rules 8, 22, 24
- **Amends:** ADR-0161 §4 / ADR-0164 §1 (who counts: "a human" becomes "a human or an allowed bot")

## Context

The M37 watcher starts a feedback round only for a **human's** changes-requested review, commenting review with a
body, or unresolved review thread; every bot is ignored so that CI bots, linters and the factory itself never drive a
round. Teams now ask review bots (GitHub Copilot code review, for example) to review the factory's pull requests, and
want those reviews addressed exactly like a colleague's. Ignoring every bot makes that impossible; counting every bot
would let any noisy integration start rounds.

## Decision

1. **A per-repository allowlist.** `Repository.spec.pullRequests.feedback.allowedBots` (a set of forge logins) is a
   typed field on the `Repository` definition CRD, resolved from the API server (rule 22) into
   `repository.Repository.FeedbackBots`. Absent or empty means **humans only** — the previous behaviour.
2. **Exact login, case-insensitive.** A bot counts only when its login equals an allowlist entry ignoring case (forge
   logins are case-insensitive); no prefixes, globs or patterns. A bot may post under several logins (Copilot's review
   as `copilot-pull-request-reviewer[bot]`, its inline comments as `Copilot`); list each.
3. **Who counts** (`prfeedback.Counts(login, kind, allowedBots)`): a human always; a bot only when allowlisted; the
   factory's own (marked, attributed `factory`) **never** — even when its login is on the list. All other rules are
   unchanged: approvals and empty commenting reviews never start a round, resolved threads never do, seen marks and the
   settle window apply as before, and every round still waits at the human triage gate (rule 8).
4. **The item's repository.** The watcher resolves the item's first repository through the `repository.Resolver`
   port (wired in the composition root); no resolver or no repository means humans only. A resolve error is returned
   (the watch retries), never silently treated as an empty list. This includes a deleted repository (NotFound): the
   watch stays stalled and visible until the definition is restored or the item is closed, rather than quietly
   changing who may start a round.
   A thread counts by the author of its **first** comment (unchanged): a human reply in a thread a non-allowed bot
   started does not start a round; the human starts a new thread or review instead.
5. **Out of scope.** P2's `review-follow-up` watcher (ADR-0172) keeps counting only human replies: there the factory
   reviews someone else's pull request and follows up on its *author's* answers, and a bot reply is not an author's
   answer. Extending it needs its own decision.

## Consequences

- Copilot (or another chosen review bot) on the factory's pull request starts one triaged round, like a human.
- The allowlist is neutral (a login on any forge, rule 24) and authored per repository in Git, applied as a CR.
- A mis-typed login silently does nothing; the console shows the item as awaiting feedback.
