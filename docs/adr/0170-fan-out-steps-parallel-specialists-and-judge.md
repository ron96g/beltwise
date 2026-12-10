# ADR-0170: Fan-out steps — parallel specialists joined by a judge

- **Status:** Accepted (implemented by item P1); branch expansion per family added by ADR-0207
- **Date:** 2026-12-01
- **Supersedes:** ADR-0098 (parallel specialist review, v1, Proposed) — generalised from reviews to any stage
- **Builds on:** ADR-0117 §3 (multi-step stages), ADR-0118 §6 (delegation recorded), ADR-0121 (stages communicate
  through artifacts), ADR-0138 (restart from a step), ADR-0156 (loops), ADR-0162 (Done means published), rules 4, 6, 14

## Context

A stage's steps run one after another, one AgentRun each. Some work is better done by **several specialists in
parallel on the same input** — the motivating case is review: one generalist reviewer misses what a security, a
correctness, a design and an API-compatibility specialist would each catch. Their findings overlap and must be merged,
de-duplicated and ranked before a human sees one result at the gate. This applies to `pr-review` (`analyze`) and to
`factory-plan` (`code-review`), and later to other fan-outs (per module, per Unit).

v1's ADR-0098 designed this for reviews only and was never built. This ADR makes it a generic step kind.

## Decision

### 1. A fan-out step and an ordinary judge step

A stage step may declare `fanOut` instead of a single `agentRef`. The step completes when its branches are done; the
**next ordinary step** — the judge — reads all their outputs:

```yaml
steps:
  - name: specialist-review
    inputs: [signal, research-notes, pr-explanation, pr-context]
    fanOut:
      maxParallel: 4
      output: branch-findings          # each branch publishes one of these
      branches:
        - { name: security,    agentRef: { name: security-reviewer },    skillRefs: [{ name: security-review }] }
        - { name: correctness, agentRef: { name: correctness-reviewer }, skillRefs: [{ name: correctness-review }] }
        - { name: design,      agentRef: { name: design-reviewer },      skillRefs: [{ name: design-review }] }
        - { name: api-compat,  agentRef: { name: api-compat-reviewer },  skillRefs: [{ name: api-compat-review }] }
  - name: judge
    agentRef: { name: review-judge }
    skillRefs: [{ name: review-judging }]
    inputs: [signal, pr-explanation, { type: branch-findings, from: specialist-review, all: true }, fan-out-summary]
    outputs: [pr-review-report]
    outcomes: [accepted, partially-accepted, rejected]
```

- A branch has a `name`, an `agentRef`, `skillRefs`, an optional `model.tier` and an optional `focus` (a short
  instruction appended to the task). Refs are validated like any step's (validate.py, admission).
- Every branch receives the step's inputs — **all branches see the whole change** (no relevance filtering now).
- A branch source other than the static list (one branch per Unit, per changed module) is a **registered branch
  source** seam (rule 4); only `static` exists now.
- An input may now select **all** artifacts of a type from a named step of the current round
  (`{type, from, all: true}`), delivered as one file per branch plus the index. Without `all`, inputs keep "newest of
  the type".

### 2. Execution: reconciled, parallel, bounded

```mermaid
sequenceDiagram
  participant C as WorkItem controller
  participant B as branch AgentRuns
  participant J as judge AgentRun
  C->>C: enter fan-out step (round r)
  C->>B: create up to maxParallel branch runs<br/>(deterministic names: stage-step-branch-r)
  B-->>C: terminal (Succeeded / Failed)
  C->>B: create the next queued branches as slots free up
  C->>C: all branches terminal → record fan-out-summary
  C->>J: run the judge step with every branch-findings
  J-->>C: pr-review-report → stage gate
```

- The WorkItem controller creates the branch runs; nothing waits in a process (rule 6). Names are deterministic
  (`<item>-<stage>-<step>-<branch>-r<round>`), so a restart of the control plane creates only missing branches.
- **Parallelism is bounded twice:** the step's `maxParallel` (default 4) and a **global cap** on concurrently running
  AgentRuns in the control plane (`--max-concurrent-runs`, a process flag). Branches beyond either cap wait as
  not-yet-created runs; the controller requeues and creates them as slots free.
- Branch runs are ordinary AgentRuns with `spec.fanOut {step, branch}`; each has its own transcript (observed and
  reported, rule 14), token and sandbox; they are read-only on the code (no export is ingested from a branch).

### 3. Failures: best effort

- A branch that fails is **not retried** and does **not block**: the judge runs with what returned.
- The controller records a produced **`fan-out-summary`** input (branch, agent, state, failure reason) so the judge
  — and the human at the gate — see which specialties are missing; the judge's skill must state missing specialties in
  its result.
- Guard: if **no** branch succeeded, there is nothing to judge — the item is **Blocked** with the branches' reasons
  (a restart re-runs the step).

### 4. The judge combines, de-duplicates and ranks

- The judge is an ordinary step with an agent (`review-judge`) and a skill (`review-judging`). It reads every branch's
  `branch-findings` and produces the stage's normal output (`pr-review-report` in `pr-review`, `code-review-report` in
  `factory-plan`).
- It **merges and de-duplicates** findings across branches, ranks them, and decides the verdict. There is no
  deterministic pre-merge in code; the judge owns the combination.
- **Attribution is kept:** every finding in the result lists `raisedBy` (the branch names that raised it), and every
  branch finding the judge **drops** is listed under `dropped` with a reason (duplicate of X, out of scope, wrong). The
  result types gain these fields (`pr-review-report` v5, `code-review-report` v3); `publish_artifact` checks that every
  `raisedBy` names a branch of the round and that every branch finding is either kept or dropped (no silent loss).

### 5. Branch findings

A new ArtifactType `branch-findings` (json, versioned schema, bounded): `branch`, `focus`, `summary`, `findings[]`
(`id`, `severity`, `path`, `line`/`startLine`/`side` as in ADR-0136, `message`, `suggestion?`, `evidence`), and
`notes` (what the specialist checked, what it could not). A branch may publish no findings (an empty list with a
summary), never nothing.

### 6. Restart, loops, console

- **Restart from the fan-out step** (ADR-0138) re-runs all branches and the judge; **restart from the judge** re-runs
  only the judge on the kept branch findings. Restarting a single branch is a seam.
- Loops (ADR-0156) treat the fan-out step as one step; a loop back re-runs it whole.
- The console shows a fan-out step as a **group of parallel branches** (state, agent, finding count, failure reason),
  each opening its run inspector; the judge's result shows each finding's `raisedBy` badges and a folded "dropped"
  list.

### 7. First uses

- `pr-review` `analyze`: `research-change` → `explain-change` → **`specialist-review` (fan-out)** → **`judge`**
  (replacing `review-change`).
- `factory-plan` `code-review`: the same pattern on the candidate, with `review-obligations` (C15) delivered to the
  judge so manual obligations are still assessed.
- New agents (`security-reviewer`, `correctness-reviewer`, `design-reviewer`, `api-compat-reviewer`, `review-judge`)
  declare only `model.tier` (rule 17) and get skills that state their focus and the shared findings schema.

## Consequences

- Reviews become several focused passes and one merged, attributed result; the human still decides at the gate.
- Cost grows with the number of branches (each sees the whole change); `maxParallel`, the global cap and per-branch
  tiers control it. Relevance filtering is the next lever (seam).
- The engine gains one step kind (fan-out) and one input mode (`all`); everything else — runs, transcripts, gates,
  restarts — is reused.
- **Judge-only merging (accepted risk).** Without a deterministic pre-merge, the judge sees every duplicate; its cost
  and the chance of a missed merge grow with the number of branches. The publish check (`raisedBy` names a branch,
  every branch finding is kept or dropped) bounds the damage. A code pre-merge (fingerprint: path, overlapping lines,
  kind) can be added later in front of the judge without changing the judge's contract.
- **Best effort (accepted risk).** A failed specialist does not block, so a result can look complete while a
  specialty is missing; only the `fan-out-summary` and the judge's stated gaps show it. If a specialty must never be
  optional, a per-branch `required` flag (a failed required branch blocks the item) is the planned addition.
- ADR-0098's status becomes "Superseded by ADR-0170".

## Implementation notes (P1)

- The `{type, from, all: true}` input is a typed sibling list, `steps[].inputsFrom`, rather than a mixed string/object
  `inputs` list: a CRD list has one item type. The judge declares `fan-out-summary` in `inputs` and the branch outputs
  in `inputsFrom`. Each branch output reaches the run as an input named `<type>-<branch>` (the run job's
  `inputs[].name`, contracts/runtime-session.md), so one file per branch.
- The report versions are `pr-review-report` v6 and `code-review-report` v4 (P2 and C30 had taken v5 and v3).
  `raisedBy` entries are `{branch, findingId, family?}`: the judge cites a branch finding by branch name and id, and
  `family` is refused from an agent — MM1 (ADR-0188 §2) writes the observed family there at publish.
- The judge steps keep the earlier step names (`review-change` in `pr-review`, `ai-code-review` in `factory-plan`) so
  restarts, gates and history that name them still hold; the fan-out step is `specialist-review`.
- The global cap of §2 is the flag `--max-concurrent-branches` (default 8, `FACTORY_MAX_CONCURRENT_BRANCHES`), named
  for what it bounds: it counts unfinished branch runs in the item's namespace (the factory's one namespace today) and
  only delays creating branches; other runs are not capped.
- A branch is read-only twice: the control plane never ingests its export, and its run job carries `readOnly: true`,
  so the data plane withholds every editing and shell tool (`edit`, `write`, `patch`, `multiedit`, `apply_patch`,
  `bash`) from its agent and subagents whatever they declare (contracts/runtime-session.md). The checkout itself stays
  writable (a read-only mount is a sandbox-backend change, not needed while no tool can write).
- Branch run names are DNS-safe and bounded (`fanout.RunName`: a hash of the prefix past 200 characters, the round
  suffix kept). A branch source that cannot resolve its branches blocks the item with the reason (ADR-0156), never
  fails it. Several publish validators of one type (e.g. the judge's attribution and the plan checks) report all their
  violations as one repair error.
- A branch's model is its tier (rule 17). MM1 assigns a concrete model per branch run from `fanout.Branch` without
  changing the branch source.
- The console renders `raisedBy` badges and the dropped list in the `pr-review-report` view; `code-review-report`
  shows them through the schema-driven renderer.
