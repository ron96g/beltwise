# ADR-0172: Pull request review follow-up rounds — bounded replies, reactions, new findings only on new code

- **Status:** Accepted — implemented as item P2 (§8; workflow §9; the autopilot §10 is not built)
- **Date:** 2026-12-02
- **Builds on:** ADR-0129 (`pr-review` ported, `prReview` effect), ADR-0136 (inline findings, `ParsePatch`),
  ADR-0158 (`pr-context`, factory-marked posts), ADR-0161/0164 (watch gate, watcher registry, settle window, seen
  marks), ADR-0141 (upstream state, re-pin), ADR-0163 (forge neutrality, rule 24), ADR-0156 (one generic loop),
  rules 4, 7, 8, 14, 24
- **Amends:** ADR-0158 (a marker on a reply in the item's own review thread is honoured; `pr-context` threads gain
  `factoryComments`, `awaitingFactory`, `acknowledged`)

## Context

The factory reviews a colleague's pull request (`pr-review`), a human approves the review, and it is posted. When the
author answers the factory's comments or pushes fixes, nothing happens: the item is Done. Today a human must
refresh the item and restart the review by hand (M30, M24); the new round reads the replies through `pr-context` and
the skill tracks earlier factory findings, but nothing **bounds** what it posts.

Running this automatically has one clear risk: **an agent arguing with an author**. Each author reply would start a
round, each round could answer again, and a thread grows without end. A second risk is **scope creep**: every
re-review finds new nitpicks on code that was already reviewed, so a review never converges.

The bounds must be enforced by the factory, not requested in a prompt.

## Decision

### 1. `pr-review` watches the pull request after it publishes

`pr-review` gains an `await-replies` stage after `publish-review`: a `watch` gate (ADR-0161) with a new registered
watcher, `review-follow-up`. It starts one **follow-up round** when, since the last round's seen marks:

- a **human, non-factory** reply lands in a thread the factory opened, or
- the author pushes **new commits** (the upstream head moves, ADR-0141).

Bot replies, the factory's own posts and replies in resolved or outdated threads never start a round. A burst is
batched by the settle window (ADR-0164). Merged or closed → the item is **Done** / **Closed**. The number of rounds is
bounded by the stage's `loop.maxAttempts` (default 5); exhaustion ends the item **Done** — the factory's part is
over, it is not a failure — with a message naming the threads still open and the handed-over ones listed in the console.

A round re-pins `spec.revision` to the upstream head when it moved (the Workspace is re-prepared, ADR-0141) and
enters the `follow-up-review` stage with a fresh round (§9).

```mermaid
flowchart LR
  P[publish-review] --> W{await-replies<br/>watch}
  W -->|author reply or new commits<br/>settled| R[follow-up round:<br/>analyze → verdict gate]
  R --> P
  W -->|merged| D[Done]
  W -->|closed| C[Closed]
  W -->|rounds used up| D2[Done]
```

### 2. Every factory thread gets exactly one verdict per round

In a follow-up round the review report lists every factory thread with a new author reply, each with one verdict:

| Verdict | Effect on the forge | Allowed |
|---|---|---|
| `addressed` | a reaction (👍) on the author's reply; no comment | always |
| `follow-up` | one more comment in the thread | only while the thread's **budget** is unused |
| `hand-over` | a reaction (👀); the thread is listed for the human in the console | always; the only choice besides `addressed` once the budget is used |

The **follow-up budget is one comment per thread**: a thread holds at most the original finding and one follow-up;
after that it belongs to a human. The factory **never resolves** a thread — resolving stays the reviewer's act; the
reaction says "the factory considers this done". The reaction goes on the author's latest reply in the thread; when the thread was addressed by new commits without a
reply, it goes on the factory's own comment together with a short "addressed in `<sha>`" reply, which does **not**
use the follow-up budget (it is factory-generated text, never agent-written). A thread with the factory's `addressed` reaction, resolved or
outdated, never counts as awaiting a reply again.

### 3. The factory counts, `publish_artifact` refuses

The budget and the scope are enforced at publish (a structured repair error; nothing is recorded), never trusted from
the agent:

- the factory derives, per thread, the number of **factory-marked** comments from `pr-context` (ADR-0158) — the
  agent's claims are not used;
- a `follow-up` on a thread whose budget is used is refused;
- a thread with a new author reply that has no verdict is refused (none is silently dropped);
- a verdict on a thread that is not a factory thread with a new reply is refused.

`pr-context` gains, per thread, a stable neutral `threadId`, `factoryComments` and `awaitingFactory` (a human reply
after the factory's last post), computed by the factory.

### 4. New findings only on new code

A follow-up round may raise **new findings only on lines changed since the last reviewed revision**:

- the round receives the last reviewed revision; a produced `review-delta` input carries the diff from it to the
  pinned head (paths, hunks; the same pure `ParsePatch`, ADR-0136);
- a new finding whose `path`/`line` is outside that delta is refused at publish, as is a general finding (no path) in
  a follow-up round;
- with no new commits, a round has no delta and may raise **no** new findings — it only answers threads.

There is no numeric cap on new findings; a seam (`maxNewFindings` on the stage) is noted, not built.

### 5. The report shape

`pr-review-report` gains (next schema version, after P1's) an optional `threads[{threadId, verdict, body?}]`
(`body` required for `follow-up`, forbidden otherwise) and a `round: initial | follow-up`. An initial round has no
`threads`. The same version removes the deprecated `side` aliases `RIGHT`/`LEFT` kept by F1 (only `new`/`old`). The verdict (`approve` / `request-changes` / `comment`) still applies to the round's review, if any
(a round with only reactions and replies posts no review).

### 6. Publishing is neutral and idempotent

The `prReview` effect is extended, through the outbox (rule 7):

- follow-up comments go through the existing `ReviewReplyPublisher` (ADR-0161), keyed by item, round and thread;
- reactions go through a new neutral port, `ThreadAcknowledger.Acknowledge(ctx, ref, threadId, kind)` with
  `kind ∈ {addressed, handed-over}`, registered **per forge** (rule 24): GitHub maps them to `+1` / `eyes` reactions on
  the reply comment (adding the same reaction twice is a no-op), GitLab to `thumbsup` / `eyes` award emoji (F2);
- a thread addressed by new commits without an author reply gets the `addressed` reaction on the factory's own comment
  plus one short **factory-written** reply "Addressed in `<sha>`." (marked `kind=addressed`). It is not agent text and
  **never uses the follow-up budget**; it is posted once per thread (the handler re-reads the thread and skips it when an
  acknowledgement is already there);
- a reaction the forge refuses is a permanent publication error that blocks the item (ADR-0162).

### 7. The human stays in the loop

Every round passes the existing `review-verdict` human gate (rule 8): the human sees each thread with its verdict and
the proposed follow-up text, and the new findings, before anything is posted. The console's item view lists the
**handed-over** threads (with links) as the human's open work; the round card shows replies, reactions and new
findings.

### 8. Implementation (P2)

After F1 (the neutral thread and reaction vocabulary): the `review-follow-up` watcher; `pr-context` thread fields;
the `review-delta` producer; the report schema; the publish checks; `ThreadAcknowledger` for GitHub; the
`pr-review` workflow's `follow-up` phase (§9) and the `pull-request-follow-up` skill; the console thread list. The
autopilot (§10) is not built. Acceptance tests against a fake GitHub server.
GitLab's acknowledger follows with F2.

### 9. The workflow shape

The first review (`construction`) is unchanged. A second phase, `follow-up`, loops until the pull request is merged or
closed — the same shape as `factory-plan`'s feedback phase (ADR-0161). A follow-up round runs **one** step with its own
skill (`pull-request-follow-up`), not the full research → explain → review chain, and has its own gate criteria.

```mermaid
flowchart TD
  subgraph construction [construction: first review, unchanged]
    A[analyze<br/>research → explain → review] --> V{review-verdict<br/>human gate}
    V -->|reject| A
    V -->|approve| P[publish-review]
  end
  subgraph followup [follow-up]
    W{await-replies<br/>watch, settle window}
    F[follow-up-review<br/>one verdict per thread<br/>findings on new code only]
    FV{follow-up-verdict<br/>human gate}
    FP[publish-follow-up<br/>reactions, replies, new findings]
    W -->|replies| F --> FV
    FV -->|reject| F
    FV -->|approve| FP --> W
  end
  P --> W
  W -->|merged| D[Done]
  W -->|closed| C[Closed]
```

Sketch (the authored YAML is fixed in P2):

```yaml
    - name: follow-up
      stages:
        - name: await-replies
          gate:
            type: review-follow-up
            settleSeconds: 120
            routes:
              replies: { next: follow-up-review }
              merged: { end: true }
              closed: { close: true }
        - name: follow-up-review
          loop: { maxAttempts: 5 }
          steps:
            - name: answer-threads
              agentRef: { name: reviewer }
              skillRefs: [{ name: pull-request-follow-up }]
              inputs: [signal, pr-context, review-delta, pr-review-report]
              outputs: [pr-review-report]
          gate:
            type: human-approval
            approvers: [{ role: tech-lead }]
            criteria:
              - Each addressed reaction is earned by the reply or commit
              - A follow-up is necessary, concrete and courteous; disagreement is handed over
              - New findings are about the new commits only
            routes:
              approve: { next: publish-follow-up }
            onReject: { next: follow-up-review }
        - name: publish-follow-up
          publish:
            effects:
              - { type: prReview, artifactRef: pr-review-report, reviewStage: follow-up-review }
          next: await-replies
```

### 10. Later: autopilot (needs its own ADR)

The trigger is already automatic (the watcher, §1). What remains manual is the human gate per round. Posting a round
without a human decision bypasses a `human-approval` gate, so it needs its **own ADR** (rule 8) and is **not** part of
P2. The intended shape, recorded as a seam only: an optional, per-`Source` `autoApprove` policy on the follow-up gate:

| Level | Posts without a human | Still waits for a human |
|---|---|---|
| `off` (default) | nothing | every round |
| `reactions` | rounds with only `addressed` / `hand-over` | any follow-up comment or new finding |
| `replies` | reactions and follow-ups | new findings |
| `all` | everything | nothing; hand-overs reach the human |

The bounds of §2–§4 hold at every level because `publish_artifact` enforces them, not the gate: even `all` cannot
argue past one follow-up, review old code or exceed the round limit. An auto-approval would be recorded on the
`Approval` with a `policy` principal. P2 builds none of this; it keeps the follow-up gate a plain `human-approval`
gate so the policy can be added without reshaping the workflow.

## Consequences

- A review converges: each factory thread gets at most two factory comments, and later rounds look only at new code.
- The author's replies and fixes are picked up without a human restarting the item.
- Disagreement ends at a human, never in an agent loop.
- Cost: one more watcher, one produced input, schema and publish checks, one forge port.
- Accepted risk: a genuinely important issue on unchanged code cannot be raised by a follow-up round; the human can
  still raise it, or restart a full review (M24).

## Implementation notes (P2)

- `pr-review-report` v5 (P1 is not built yet, so P1 takes the next version). `round` is optional (absent = initial);
  the publish validator requires `follow-up` in a run that declares the `review-delta` input and `initial` otherwise.
- The round bound is read by the watcher from the follow-up stage's `loop.maxAttempts`, default 5; the authored
  `follow-up-review` declares no loop (a loop needs a `when` signal, ADR-0156), so the default applies. Exhaustion is the
  watch outcome `exhausted`, routed `end`.
- The watcher's state is `status.reviewFollowUp {reviewedRevision, repliesSince, seenCommentId, pendingHead}`. A round
  with new commits is level-triggered: the marks, the reviewed revision and `pendingHead` are written through the status
  subresource first, then `spec.revision` is patched (ADR-0141's re-pin, without a restart); a failed write after it
  resumes the same round from `pendingHead`, which is cleared in the status write that enters the round.
- A factory thread is one whose root comment belongs to the item's marked review; replies count as the factory's when
  their trailing marker (`kind=follow-up|addressed`) names the item. A forged marker can only make the factory quieter.
- The settle window applies to replies; new commits alone start a round at the next observation.
- The `prReview` effect is an Expander: the review (skipped in a follow-up round without findings) and one
  `publish-review-thread` message per verdict, keyed by item, round and thread (+ the restart nonce). The handler
  re-reads the thread first, so a redelivered follow-up is not posted twice. The review keeps the pre-Expander key
  (`<item>-<stage>-prreview-0-publish-r<round>`; the index is 0 in every authored workflow); a restart bumps the round,
  so a restarted publish gets a new key. Accepted risk: a workflow with `prReview` at another index would re-key.
