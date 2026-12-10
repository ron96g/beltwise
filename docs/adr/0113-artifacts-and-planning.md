# ADR-0113: Artifacts and planning

- **Status:** Accepted
- **Date:** 2026-11-28
- **Extends:** ADR-0099 (two-plane architecture), ADR-0101 (workflow engine), ADR-0103 (check runs), ADR-0112 (phase-centric item view)
- **Inherited from:** the v1 reference implementation (`../software-factory`)

## Context

The phase-centric item view (ADR-0112) shows each phase's **one main artifact** — but v2 has no artifact: the phase view
derives a stand-in from a run's result summary. v1 does not have a Plan or Unit kind either: it stores the plan and every
per-attempt result as an **`Artifact`**, gates the plan with an **`Approval`**, and derives Unit readiness from runs and
checks. Planning (a planner run producing the plan, then a human approving it) is the next capability. This records the
v2 foundation: a real **`Artifact`** kind, runs that emit artifacts, and a planner stage whose plan a human approves.

## Decision

### 1. `Artifact` is a runtime CRD; it references its `ArtifactType`

`Artifact` (group `factory.ai-dlc.io`, namespaced, **owned by its WorkItem**) is a runtime kind:

- `spec { workItemRef, stage, artifactTypeRef, content, producedBy }` — `stage` is the workflow stage/phase that
  produced it; **`artifactTypeRef` is a `LocalRef` to the `ArtifactType`** (`implementation-plan`, `spec`,
  `units-of-work`, `validation-plan`, `domain-model`, `unit-result`, `verification-report`, …) — a reference, like every
  other cross-resource link (rule 5), not a bare string; `content` is the body; `producedBy` references the producing
  `AgentRun`. **The `format` is not stored on the artifact**: it is the referenced `ArtifactType`'s `format` — one source
  of truth, so an artifact can never disagree with its type.
- An artifact is **immutable**. A newer artifact of the same `(stage, artifactTypeRef)` **supersedes** an older one via
  the label `factory.ai-dlc.io/superseded: "true"` — never by mutation.

### 2. `ArtifactType` is a definition CRD and carries a JSON Schema

`ArtifactType` is a **definition CRD** (group `factory.ai-dlc.io`, like `Workflow`) — a KRM resource applied from the
`artifacts/*.yaml` definitions, so it is cluster-native, watchable and `kubectl`-visible (ADR-0099 §2). Its `spec`
carries `format`, an optional `collection`, a `description`, and an optional **`schema { version, jsonSchema }`**. The
control plane resolves it through a `Resolver` port implemented by a **Kubernetes-backed resolver** (it reads the
`ArtifactType` resources); `tools/validate.py` validates the definition shape.

### 3. The agent publishes artifacts through a `publish_artifact` tool (validate + repair in the loop)

The scoped **tool surface** (ADR-0080 §5) exposes **`publish_artifact`**, which the agent calls in-loop (like any MCP
tool). The tool, in the control plane (the authority):

- **authorizes**: the requested `artifactType` must be one the **run declared as an output** (the stage's `outputs`,
  §4). A type the run may not publish is **refused** with a structured error naming the declared outputs — the scoped
  surface stays least-privilege, and an agent can never publish a type its stage did not ask for;
- resolves the `ArtifactType` and **validates the content against its JSON Schema (2020-12)**;
- **reports a duplicate**: if the run has already published that type, the tool **informs the caller** (it returns the
  existing artifact's name and a `duplicate` flag) and does **not** silently create a second artifact — a run publishes
  each declared output once;
- on success **records the `Artifact`** (owned by the item, `producedBy` the run, `stage` the run's stage) and returns
  `{ accepted: true, name }`;
- on a **schema violation** returns a **structured error** — the failing paths and messages — so the agent **repairs the
  content and calls again**. This is the MCP contract: a tool validates deterministically and gives the caller feedback,
  rather than failing the whole run.

The call is a factory-observed tool call (rule 14). A **non-conforming artifact is never recorded**, and a run that never
publishes a declared output is visible (a missing artifact), never silently accepted. The `AgentRun` result may also
carry a final draft list as a fallback, but the tool is the path.

A `markdown`/`yaml` type without a schema is recorded as-is; a `json` type's schema is authoritative.

**Limitation.** The `implementation-plan` schema follows the ADR-0051 decision-sheet shape, but "`recommendation` ∈
`options` when present" is **not expressible** in standard JSON Schema 2020-12 (it needs a cross-field reference to a
sibling array's values, which no standard keyword provides), so the schema does **not** enforce it; only the `id`
pattern, the `options` array shape (`uniqueItems`) and the required fields are enforced. A future ADR may add a custom
vocabulary if the constraint must be machine-checked.

### 4. The phase view shows the phase's artifact

The read-only UI API exposes an item's artifacts (grouped by stage, with their type). The phase-centric view shows the
selected phase's **main artifact** from the artifacts (deterministically: the latest non-superseded artifact of that
stage), falling back to an explicit empty state. This replaces ADR-0112's derived run-result stand-in.

### 5. Planning is a planner stage and a plan gate

A workflow stage with a planner agent produces an **`implementation-plan`** artifact (validated against its schema);
a **`human-approval` gate** follows it (the existing gate, ADR-0101). The planner's plan is the artifact a human
approves; nothing in the plan is approved by saving it. The full v1 planning contract (decision sheet, revocable
answers, approval fingerprint, review loop) is **deferred**.

### 6. Deferred (seams, not decisions)

The decision sheet and answers, the approval fingerprint/binding, the AI plan review, revision/withdrawal, and the Unit
manifest with one-at-a-time execution and readiness checks are **deferred** to the Units increment. M14 is the artifact
foundation and a planner stage; it adds no authority (rule 8) and no provider key (rule 17).

## Consequences

- Each phase has a real, durable artifact to show — the plan, the design, the units, the test results — instead of a
  run-summary stand-in.
- An artifact is immutable and addressable, so later features (evidence, review, publication) can cite an exact revision.
- The planner is an ordinary agent stage: the workflow stays data, and a plan gate is an ordinary human approval.

## Alternatives considered

- **Store the plan on `WorkItem.status`.** Rejected: it is not a single value, it must be versioned, and it does not
  belong to the item's spec/status split (rule 5).
- **A dedicated `Plan` kind.** Rejected (as in v1): the plan, the design, the units and the test results are all
  artifacts; one kind serves them, and v1 already proved the shape.
- **No artifacts (keep the run-summary stand-in).** Rejected: the phase view must show the phase's real output.
