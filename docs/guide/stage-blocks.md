---
title: Workflow reference
description: User-facing reference for workflow phases, stages, steps, inputs, outputs, gates, loops, fan-out, and publish effects.
---

# Workflow reference

Use this page after [Create a workflow](workflows.md). It describes the resources you author, not BELTWISE's internals.

## Structure

```yaml
apiVersion: factory.ai-dlc.io/v1alpha1
kind: Workflow
metadata:
  name: example
spec:
  phases:
    - name: inception
      stages:
        - name: research
          steps: []
    - name: construction
      stages:
        - name: implement
          steps: []
```

Phase and stage names are shown in the console. Stage names must be unique within the workflow. An empty `steps` list is
valid for a gate- or publication-only stage.

## Ordinary steps

| Field | Purpose |
|---|---|
| `name` | Unique step name within the stage. |
| `agentRef` | Agent to invoke: `{name: agent-name}`. |
| `skillRefs` | Optional Skills for this step; overrides the Agent's defaults. |
| `inputs` | ArtifactType names this step reads, such as `[signal, project-brief]`. |
| `outputs` | ArtifactType names this step must publish. |
| `outcomes` | Allowed structured outcomes used by a decision gate or outcome loop. |
| `model` | Optional `{tier: reasoning}` override and model-family diversity constraint. |
| `maxSteps` | Optional model/tool iteration budget for this step. |

```yaml
- name: review
  agentRef: {name: reviewer}
  skillRefs: [{name: code-review}]
  inputs: [signal, project-brief]
  outputs: [review-summary]
  outcomes: [approve, changes-requested]
  model:
    tier: reasoning
    differFrom: [implement]
  maxSteps: 25
```

An ordinary step declares `agentRef`. Tool permissions come from the Agent definition; keep them least-privilege.

## Fan-out steps

A fan-out step runs specialists in parallel on the same inputs. Each branch publishes the declared output type. A later
ordinary step can read every branch output as the judge:

```yaml
- name: specialist-review
  fanOut:
    output: branch-findings
    maxParallel: 4
    branches:
      - name: correctness
        agentRef: {name: correctness-reviewer}
        focus: Correctness, edge cases, and error handling
      - name: security
        agentRef: {name: security-reviewer}
        focus: Security, secrets, and unsafe input
  inputs: [project-brief]
  model:
    spread: families
- name: judge
  agentRef: {name: review-judge}
  inputsFrom:
    - {type: branch-findings, from: specialist-review, all: true}
  outputs: [review-summary]
```

A failed specialist does not erase the other branches' findings. If no branch succeeds, the item becomes blocked rather
than producing an empty successful review.

## Gates

Common gate forms:

| Type | Use |
|---|---|
| `human-approval` | A person reviews criteria and covered artifacts, then approves or rejects. |
| `decision` | Route on the last step's declared outcome. |
| `check` | Run one named Repository check and route on its evidence. |
| `verification-plan-review` | Review a plan and its verification approach. |
| `verified-checks` | Evaluate required check evidence for the current candidate. |
| `unit-progress` | Advance only when the declared Units have readiness evidence. |
| `verification-candidate-review` | Review the verified candidate before it advances. |
| `ticket-publication` | Review the exact ticket response and its visibility. |
| `retrospective-review` | Review an improvement proposal. |

Human approval example:

```yaml
gate:
  type: human-approval
  approvers: [{role: tech-lead}]
  criteria:
    - The output addresses the request.
    - Important claims have evidence.
  policyRefs: []  # optional ApprovalPolicies; empty means human-only
  onReject: {next: research}
```

Decision routes support `{next: stage}`, `{end: true}`, and `{close: true}`.

## Loops

```yaml
loop:
  when: {outcome: changes-requested}
  goto: implement
  maxAttempts: 2
```

Omit `goto` to redo the current stage. A Unit-implementing stage can also loop on `{check: failed}` to retry only the
failed Unit with its check failures as feedback. Every loop needs `maxAttempts`; exhaustion blocks the item for a human.

## Checks on Repositories

A `check` gate names a command declared on the item's Repository:

```yaml
# Repository spec
checks:
  build:
    command: npm run build
    timeoutMs: 600000
    scoped: true
    scopedCommand: npm run build -- --scope="$FACTORY_MODULES"
```

```yaml
# Workflow stage
gate:
  type: check
  check: build
```

A scoped check receives the resolved module scope in its environment. Shared, unknown, or unsafe-to-narrow changes use
full scope. Evidence records the effective scope and result.

## Publication effects

```yaml
publish:
  effects:
    - type: pullRequest
      draft: true
      base: main
```

| Effect | Required input or target |
|---|---|
| `pullRequest` | The item's exported candidate; optional `draft` and `base`. |
| `issue` | `artifactRef` naming the approved draft; Source must permit issue creation. |
| `prReview` | `artifactRef` naming the approved review; Source must permit the review event. |
| `reply` | `artifactRef` naming the approved response; Source must permit the requested visibility. |

Use `targetRef: {name: source-name}` to select another Source and `reviewStage` to name the earlier approval that
authorizes the effect. Publication is retried idempotently through the outbox; it is not a tool an agent can invoke
directly.

## Conditional stages

A stage can require inputs before it runs:

```yaml
requires:
  inputs: [approved-action-plan]
  otherwise: {end: true}
```

When no usable input exists, BELTWISE follows the required `otherwise` route instead of asking an agent to work from an
invented input.

## Unit execution

For plan-driven implementation, `spec.unitExecution` names the stage that implements Units one at a time:

```yaml
spec:
  unitExecution:
    stage: implement
    manifest: units-of-work
    result: unit-result
```

The manifest declares Unit dependencies, criteria, and readiness obligations. Later Units start only when their
dependencies are ready, and the stage finishes only when every Unit is ready.

## Before applying

- Every Agent, Skill, ArtifactType, Repository, Source, and ApprovalPolicy reference resolves in the same namespace.
- Every step output has an ArtifactType and a clear producer.
- Decision gate routes match declared outcomes.
- Human gate criteria explain what a reviewer must check.
- Loops have bounds and publication effects have an explicit approval path.
- A non-publishing test item succeeds before external writes are enabled.
