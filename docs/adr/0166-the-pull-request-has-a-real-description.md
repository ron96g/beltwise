# ADR-0166: The pull request has a real description

- **Status:** Accepted
- **Date:** 2026-12-01
- **Amends:** ADR-0161 (the `ship` stage of `factory-plan`)
- **Builds on:** ADR-0117 §5 / ADR-0129 §1 (publish effects), ADR-0135 (a gate covers its stage's outputs), ADR-0140
  (inline feedback), ADR-0153 (the reviewer checklist), ADR-0157 (produced inputs, check evidence), ADR-0159 (the
  verification report), ADR-0160 (Mermaid parses at publish), ADR-0163 (forge neutrality)

## Context

The factory's pull request body is a fixed template: "Opened by the software factory for work item X.", the reviewer
checklist and the human decisions. It never says what changed, why, how it was tested or what could go wrong
(telekom/controlplane#905). The repository has no PR template, and a reviewer has to reconstruct the change from the
diff. A feedback round (ADR-0161) pushes new commits but leaves the description as it was opened.

## Decision

1. **A `pr-description` artifact.** A new ArtifactType (`format: json`, versioned draft-2020-12 schema, bounded,
   `additionalProperties: false`): `title`, `what`, `why`, `how`, `tests`, `risk` (required) and `additionalContext`
   (optional). The sections are Markdown. `tests` states what was tested and the real check results at the candidate,
   and names the gaps (a criterion verified only by inspection); it never claims a pass without evidence. A drift is a
   repair error at publish (the schema), nothing recorded.
2. **Mermaid in JSON fields parses too.** `publish_artifact` parses the ```` ```mermaid ```` blocks of every string value
   of a JSON artifact with the same validator as a Markdown artifact (ADR-0160), since those fields render through the
   same Markdown view. Each string value is parsed on its own (a fence split across fields is never joined), and a
   violation names the field's JSON pointer (`field`) and the error's line within that field's text (`fieldLine`). The
   check is global, not opt-in: **every JSON publish with a Mermaid fence now depends on the parser helper** — an
   unavailable or timed-out helper fails the publish closed (ADR-0160), as for Markdown.
3. **The release manager describes the change in `ship`.** `ship` gains one step, `describe-change`
   (`release-manager` + a new `pull-request-description` skill: concise, reviewer-oriented, no marketing, cite files).
   Its inputs are `signal`, `spec`, `implementation-plan`, `domain-model`, a new produced `change-summary`, the
   `check-evidence` (ADR-0157), the `verification-report` and `feedback-plan`. A missing input (no design, no feedback
   plan on the first ship) is recorded as missing, never fabricated.
4. **`change-summary` is a produced input.** The control plane records the item's whole change — its first repository's
   pinned Workspace base to the candidate commit, `git diff --numstat` paths and line counts, never content — once per
   round through the input-producer registry (ADR-0157). At most 200 paths (`truncated` beyond). Only the item's
   **first repository** is summarised — the item's candidate commit is that repository's; the artifact names it. No
   candidate, base or summary → missing.
5. **The human approves the exact text.** The ship gate covers the stage's outputs (ADR-0135), so Action required shows
   the `pr-description` and inline feedback works on it. The gate approves the description and that the candidate is the
   one `code-review`/`verify` approved. Ship's `onReject` becomes `ship`: a plain reject (or a note on the description)
   redoes the description with the reason and **leaves the candidate unchanged**. A wrong candidate needs
   **Restart from implement**; the gate's criteria say so.
6. **The publish effect renders it.** `pullRequest` takes `artifactRef: pr-description`: the title is the description's,
   the body is `## What`, `## Why`, `## How`, `## Tests`, `## Risk`, `## Additional context` (when present), a rule, then
   the factory's own sections — the reviewer checklist with the human decisions (ADR-0153) and "Opened by the software
   factory for work item X". Without the artifact (an item from before this ADR) the body is the earlier one, unchanged.
7. **A feedback round rewrites the description.** Each pass through `ship` re-runs `describe-change` (now with the
   `feedback-plan`), and the `publish-pr` delivery for an item that already has its pull request pushes the candidate
   **and** rewrites the pull request's title and body through a new neutral connector capability,
   `source.PullRequestUpdater` (`UpdatePullRequest(src, number, title, body)`), registered per source type
   (`RegisterPullRequestUpdates`; GitHub: `PATCH /pulls/{n}`). It stays in the outbox (rule 7), once per round (the
   round's message key), idempotent (setting the same text again changes nothing), never opens a second pull request.
   A forge without the capability keeps the description it was opened with. The checklist and decisions are refreshed
   with it.
   The rewrite **overwrites human edits** to the pull request's title and description each round (the approved
   `pr-description` is the source of truth; a human changes it through the ship gate). The push happens first and is
   never forced; a failed `PATCH` then fails the delivery (retried, or blocking the item when permanent, ADR-0162) —
   re-pushing the same commit on retry is a no-op. A manual item's pull request lives on its repository's host, whose
   target is of type `github`, so the updater registered for `github` serves it; `github-pr` items never publish a pull
   request, so no updater is registered for that type.

```mermaid
sequenceDiagram
  participant E as Engine
  participant R as describe-change (release-manager)
  participant H as Human (ship gate)
  participant O as Outbox publish-pr
  participant F as Forge
  E->>R: inputs (signal, spec, change-summary, check-evidence, verification-report, feedback-plan)
  R->>E: pr-description (schema-valid)
  E->>H: Approval covers pr-description
  H->>E: approve
  E->>O: publish-pr (title, rendered body, head)
  alt no pull request yet
    O->>F: push branch, open pull request
  else feedback round
    O->>F: push branch, update title and body
  end
```

## Consequences

- Reviewers read what, why, how, the tests with their real results and the risk before the diff.
- One more agent step per ship (one model run per round); the human approves its text at the gate they already pass.
- In-flight items pick the change up at their next pass through `ship` after the updated `factory-plan` and
  ArtifactTypes are applied; an item whose ship already published keeps its body until the next round.
- The GitHub `PATCH` helper duplicates the shape of the connector's `postJSON`; folding them into one method-aware
  helper belongs to F1 (the connector code is being reshaped there).
