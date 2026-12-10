# ADR-0117: The real planning workflow — agents, skills, multi-step stages (M16–M18)

- **Status:** Accepted
- **Date:** 2026-11-28
- **Extends:** ADR-0101 (workflow engine and gates), ADR-0113 (artifacts), ADR-0114 (units), ADR-0115/0116 (definition
  CRDs), ADR-0080 (the run job)
- **Supersedes in part:** the v1-shaped `workflows/factory-plan.yaml` (it is re-authored to the v2 schema)

## Context

The v2 engine is a deliberate **walking skeleton**: `factory-plan-demo` and `factory-units-demo` run **one agent per
stage** with four gate types (`automated`, `human-approval`, `decision`, `check`). The full `factory-plan` definition
(`workflows/factory-plan.yaml`) is **v1-shaped and cannot even be applied** — the v2 `Workflow` CRD rejects `steps[]`,
`skillRefs`, `inputs`, `outcomes`, `loop`, `publish`, `planning`/`verification`, the extra gate types, object
approvers, `criteria`, `routes.*.block`, `humanInput` and `trigger`.

Three gaps stand between the skeleton and `factory-plan` running:

1. **Agents and skills are unwired.** A stage names an `agentRef`, but the agent's **prompt is never resolved or
   delivered**: `AgentRun.spec.task` is never set, so the runner's user prompt is the literal placeholder `"do the
   task"` and there is no system prompt from the agent or its skills. `Agent` and `Skill` are Markdown files
   (`agents/*.md`, `skills/*.md`), not CRDs — a rule-22 violation waiting to happen. Without this, a stage "runs" but
   the agent does not do its job.
2. **No multi-step stages, inputs, loops or publish.** The engine has one agent per stage and no `steps[]`, no input
   delivery (the agent is not given the upstream artifacts), no `loop`, no `publish`.
3. **The gate model is minimal.** Four types, `approvers []string`, no `criteria`, no role approvers.

## Decision

### 1. `Agent` and `Skill` are definition CRDs (M16)

The Markdown **frontmatter becomes the spec** and the **body becomes the instructions**:

- `Agent.spec { role, model.tier, skillRefs[], tools[], humanCounterpart }` + `Agent.spec.prompt` (the body).
- `Skill.spec { description }` + `Skill.spec.instructions` (the body).

Both are fully typed (ADR-0115 §3) with Kubernetes-backed resolvers; `agents/*.md` and `skills/*.md` are the **source
of truth to apply** as CRs, never a runtime file read (rule 22). The authored frontmatter already validates against
`schemas/common.schema.json`, so the CRD mirrors it.

### 2. The run delivers the agent, its skills and its inputs — just in time (M16)

**Superseded in part by ADR-0118.** At an agent stage the engine resolves the stage's `agentRef` and its `skillRefs`, but
does **not** assemble a prompt: the `Agent`/`Skill` CRs are **materialized as OpenCode config** (`.opencode/agents`,
`.opencode/skills`) and the declared **inputs** are written as **readable files with a short index**. OpenCode then loads
the agent's system prompt, advertises each skill by **id + name + description** (the body loads only when the model calls
the `skill` tool) and reads inputs on demand. The model tier resolves through the `ModelProvider` proxy (rule 17); the
factory sets the agent's `permissions` and tools; no definition is inlined into a prompt and none is read from disk
(rule 22). See ADR-0118.

### 3. Stages may have ordered steps (M17)

A stage declares `steps[]`: `{ name, agentRef, skillRefs[], model.tier, inputs[], outputs[], outcomes[] }`. The engine
runs the steps **in order**; each step is one `AgentRun` (its own agent, skills, inputs, outputs). A step's `outcomes`
are recorded and feed the stage's gate. A stage with no `steps` keeps today's single-agent behaviour (back-compatible).

### 4. Loops (M17)

A stage declares `loop: { when: { outcome }, goto, maxAttempts }`. When a step's outcome matches, the item returns to
the named stage, **bounded** by `maxAttempts`; exceeding it is a visible failure, never a silent success.

### 5. The gate model grows (M18)

The remaining gate types (`verification-plan-review`, `verified-checks`, `unit-progress`,
`verification-candidate-review`) become **registered gate evaluators** (rule 4) or are expressed as the existing types
plus routes — the choice is per type. A gate carries `criteria` (the review criteria shown to the human) and
**role-based** approvers (`[{ role }]`). `publish` is a stage effect: a draft PR opened from the item's exported commit
(the outbox does the outbound call, rule 7). It runs only **after the stage's gate has passed** — an approval gate defers
it to the human's decision, so a rejected stage opens no pull request.

### 6. `factory-plan` is re-authored to the v2 schema and runs (M18)

`workflows/factory-plan.yaml` is rewritten to the v2 `Workflow` schema (phases → stages → steps) and applies as a CR.
An item flows through it end to end: classify → triage → plan → spec-review → **human plan approval** → design →
implement (Units, one at a time) → code-review → verify → ship.

### 7. Deferred (seams, not decisions)

`spec.planning` / `spec.verification` policy blocks, `trigger`, `humanInput`, `sets`, `routes.*.block`, the monitoring
loop and the retrospective workflow are **deferred** until they have a consumer. `ToolServer`/`KnowledgeSource`
(an agent's `tools`/`toolServerRefs`) are C3.

## Consequences

- An agent stage becomes real: the agent runs its authored prompt with its skills and the upstream artifacts, and
  produces its declared, schema-validated outputs.
- The workflow definition expresses the factory's actual process (multi-step, loops, gated reviews) as data.
- Every definition an agent needs (`Agent`, `Skill`) is a resource resolved from the API server (rule 22), and the run
  job is the single delivery channel to the data plane (rule 19: the data plane still has no authority).

## Alternatives considered

- **Keep `Agent`/`Skill` as Markdown files read by the runner.** Rejected: rule 22 — a definition is a CR, and the data
  plane must not read definitions.
- **A `steps[]` list of AgentRuns under one stage vs. flat stages.** Rejected: `factory-plan`'s stages have ordered
  steps with their own agents and gates; flattening loses the stage/gate structure the UI and the engine use.
- **Implement every v1 gate type as its own evaluator at once.** Rejected (rule 13): each is added when a workflow
  needs it; the four existing types already express the skeleton.
