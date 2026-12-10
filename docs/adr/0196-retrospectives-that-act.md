# ADR-0196: Retrospectives that act — evidence, action items, measured effect

- **Status:** Accepted
- **Date:** 2026-12-05
- **Amends:** ADR-0129 §2 (the retrospective of M21: "approval authorizes nothing")
- **Builds on:** ADR-0139/0149 (decision sheet and ledger), ADR-0157/0158 (produced inputs), ADR-0161 (pull request
  feedback loop), ADR-0176 (observed tool results), ADR-0181 (model families), ADR-0195 (definitions repository)

## Context

`factory-retrospective` (M21) let an analyst propose a Markdown improvement from the item's intent alone: it had **no
evidence**, and an approval authorized nothing, so a retrospective never changed the factory. The factory records
everything needed to do better — gate decisions with reasons, feedback notes, attempts, Blocked/Failed messages, check
failure classes and every refused `publish_artifact` call (C28) — and its definitions now live in their own repository
(ADR-0195), where a change is an ordinary reviewed pull request. We also want to **prove** that a retrospective improves
quality from the factory's observed record, never from an agent's claim.

## Decision

The MVP reuses existing machinery; a human reviews the action items and the pull request, so guardrails stay light.

### 1. `retrospective-evidence`, a produced input

A control-plane input producer (the ADR-0157 registry) records, once per round and owned by the item, the observed
record of a **window** (default 7 days; a `window: <n>d` line in the item's description overrides it — the least
invasive typed-enough parameter, no new field). It reads the API server and the transcript store and excludes every item
of the retrospective's own workflow. Per workflow/stage/agent group it lists the runs, max attempts, rejected gates with
the human's reason, submitted feedback, publish refusals (a `tool:publish_artifact` call followed by a
`tool-result:publish_artifact` answer with violations), failed checks with their `failureClass`, and items stopped
Blocked/Failed — each naming its run/item/approval. It adds the count of answered clarifications, a **metric table**
(§3) and the measured effect of earlier action items (§5). Bounded (`truncated`), redacted; an empty window is recorded
with empty sets, never fabricated. The pure builder is `internal/retro`. A run whose observed record cannot be read is listed in
`transcriptUnavailable` and left out of `publish-refusals`' samples — never counted as zero refusals.

The `window: <n>d` line is an **MVP** parameter: a typed field (e.g. `spec.parameters.window`) is the planned move.
Editing the description changes the window from the item's next round on (each round's evidence is recorded once).

### 2. A typed `retrospective-report` whose action items are the decision sheet

`retrospective-report` (JSON, draft 2020-12): `window`, `summary`, `wentWell[]`, `issues[]` and `decisions[]`, where each
decision **is** one action item: options `[accept, reject]` (Other + note = edit), `target {kind, name}`, `problem`,
`evidence[]`, `proposal`, `expectedEffect {metric, scope, target, minSamples}`. The existing mechanism does the rest:
one decisions Clarification per stage visit (Action required, DecisionsView), the stage re-runs once with the
`decision-ledger`, publish refuses a re-opened or paraphrased decision (`decisions.Validate`, now also registered for this
type), and decided items move to `resolved` with their fields. The generic schema renderer shows it (no custom renderer).
At publish an enricher writes every `expectedEffect.baseline` from the item's evidence metric table (a metric/scope
without data gets a zero-sample baseline) and `previousEffects` from the evidence — the agent's values are replaced. With no evidence every baseline is "no
baseline" (zero samples); unparseable evidence refuses the publish with the parse error.

### 3. Registered, pure metrics

`retro.Metrics` is a registry keyed by name (rule 4); every metric is lower-is-better and returns `{value, samples}`:
`publish-refusals` (refused calls per run, or per call for an artifact type), `gate-rejections` (rejected/decided,
stage or workflow), `attempts-to-ready` (runs per item/stage/step/Unit), `blocked-or-failed` (items of a workflow),
`feedback-notes` (submitted notes per run of the producing agent/stage), `run-duration` (seconds per finished run — the
cost metric; token usage is a seam until the proxy records it per run). Each registered metric also carries its
**display** for a scope — label, unit (`percent`, `perRun`, `count`, `seconds`), direction and sample noun — which the
publish enricher writes onto every expected effect and earlier-item measurement, so the console states an effect in
plain language ("Refused publishes · now 38.5 % → goal ≤ 10 % · lower is better") without hard-coding any metric.

### 4. Version attribution

`AgentRun.status.definitions[] {kind: Agent|Skill, name, hash}` records, once when the run starts, the first 12 hex
digits of the SHA-256 of the content delivered for its agent, subagents and skills. Resolved definitions carried no
version before; a content hash needs no change to the resolver ports and identifies exactly what the run saw. Metrics
compare per version, not only per time window; the evidence's metric rows list the versions seen.

### 5. Measured effect of earlier action items

For each earlier retrospective's accepted item with an expected effect, the evidence's `previousActionItems[]` compares
the factory's baseline with the current value over runs **since the decision and not on a baseline version**, with the
sample size and a deterministic verdict (the look-back is capped at `retro.MaxLookBack`, 90 days, so a comparison never
reads unbounded history): `insufficient-data` (fewer than `minSamples`, default 5), `improved` (below the
baseline and at/under target, or ≥10 % below), `regressed` (≥10 % above, or above a zero baseline), `no-change`, or
`not-applied` (the pull request is not merged and no new version of the target ran). The analyst must address each; a
regression may become a revert action item.

### 6. The workflow implements accepted items

`factory-retrospective` v2: **analyze** (propose → challenge on a different model family, loop on changes-requested) →
decisions → `retrospective-review` gate → **implement** (`developer` + skill `retrospective-implementation`, input
`accepted-action-items`: a produced input with only accepted/edited items) on the `software-factory-manifests`
`Repository` (the `retrospective` Source's default) → check gate `definitions` in the `manifests` sandbox profile
(Python + yamlfmt provided as profile tools) → **ship** (draft pull request, `pr-description`) → the M37 feedback loop.
The pull request body states each accepted item's metric, scope, factory baseline and target ("Expected effects").

### 7. Nothing accepted ends the item; a check with no candidate blocks

A live run (retro-001) produced no action items; after the gate the implement stage changed nothing and the check gate
failed the item ("no candidate commit"). Two generic fixes, no switch on workflow names:

- **Stage input requirement.** `StageSpec.requires {inputs, otherwise: {next|end|close}, message}`: before a stage
  starts a run in its round, the engine checks each input's availability — a registered probe per ArtifactType
  (rule 4; `accepted-action-items` is available only when an action item was accepted or edited), else a live artifact
  of the type. Unavailable → the stage is not run and the item follows `otherwise`. `factory-retrospective`'s implement
  stage requires `accepted-action-items` and otherwise ends Done with "no action items accepted; nothing to implement"
  (no items, or all rejected). The compiler checks that exactly one destination is set and that `next` exists.
- **A check gate with no candidate** now leaves the item **Blocked** (not Failed) with an actionable message (restart the
  stage, or end the item) — C29's (ADR-0178) direction for a human-resolvable stop.

### 8. No unbounded rounds (live retro-002)

retro-002 entered `implement` 18 times: its `definitions` check failed every time as **infrastructure** (the `manifests`
profile provisioned `python` with `uv`, which is not on the sandbox PATH), and the check gate's declared route
`fail: {next: implement}` re-entered the stage with a new round each time — the agent changed nothing, the check could
not run, forever. Fixes:

- **An infrastructure check failure blocks**: the check gate never follows its fail route when the check could not run;
  the item is Blocked with the reason and "fix the environment, then restart the stage".
- **Bounded stage entries**: `enterStage` refuses to enter a stage more than `MaxStageVisits` (10) times between
  restarts (visits are derived from the item's non-superseded runs, so a human Restart resets it); the item is Blocked
  with "entered N times without converging". Defence in depth for any route, loop-less or not.
- **The profile tool**: `python` is the image's (locally the host's) `python3` behind a wrapper, with pyyaml/jsonschema
  installed into the tool cache only when missing.
- The decision sheet's buttons are generic ("Submit decisions", "Confirm decisions").

## Consequences

- A retrospective can change the factory, always through human decisions and a reviewed pull request.
- Quality claims rest on the observed record; small samples say `insufficient-data`.
- Old `improvement-proposal` artifacts stay readable; the type remains for history.

## Later

- **RT2 — replay benchmark** (the strong evidence): golden items run on the old and the new definition version, judged
  by a model of a different family (ADR-0181); not built now.
- Token cost per run once the proxy records usage; a scheduled retrospective trigger.
