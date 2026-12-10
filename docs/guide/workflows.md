---
title: Create a workflow
description: Compose agents, skills, artifacts, gates, checks, loops, and publication effects into a BELTWISE workflow.
---

# Create a workflow

A Workflow is the user-facing journey of a WorkItem: phases contain stages, and stages contain ordered agent steps and
optional gates, loops, and publication effects.

The public quickstart installs `guided-review`, a deliberately small starting point:

```yaml
apiVersion: factory.ai-dlc.io/v1alpha1
kind: Workflow
metadata:
  name: guided-review
spec:
  phases:
    - name: discovery
      stages:
        - name: brief
          steps:
            - name: research-and-write
              agentRef: {name: repository-guide}
              skillRefs: [{name: repository-briefing}]
              inputs: [signal]
              outputs: [project-brief]
          gate:
            type: human-approval
            approvers: [{role: tech-lead}]
            criteria:
              - The summary addresses the work item's intent.
              - Findings are grounded in cited repository files.
              - Recommendations name important unknowns.
            onReject: {next: brief}
```

The agent reads `signal`, publishes `project-brief`, and the gate waits for a person. Rejecting returns to `brief` with
the reason as feedback; approving completes the item.

## Design the journey first

1. **Name the outcome.** A reviewed brief, changed code, a posted review, or an approved reply.
2. **Choose the fewest stages.** Add a stage when it produces a meaningful artifact or decision, not for every prompt.
3. **Declare inputs and outputs.** Make context flow explicit through ArtifactTypes.
4. **Assign narrow agents and reusable skills.** A step chooses an Agent and may override its skills or model tier.
5. **Place human gates at irreversible or judgment-heavy points.** Do not ask for approval after every mechanical step.
6. **Bound every retry.** Use a loop with `maxAttempts`; a workflow must not retry forever.
7. **Publish deliberately.** Publication effects run only after the stage's work and gate succeed.

## Add a decision gate

A decision gate routes using one of the last step's declared `outcomes`:

```yaml
- name: triage
  steps:
    - name: classify-request
      agentRef: {name: triager}
      inputs: [signal]
      outputs: [triage-report]
      outcomes: [ready, needs-info, reject]
  gate:
    type: decision
    routes:
      ready: {next: research}
      needs-info: {next: clarify}
      reject: {close: true}
```

Use `{next: stage-name}` to continue, `{end: true}` to finish Done, and `{close: true}` to finish Closed. An agent that
needs information should use the factory's clarification mechanism rather than inventing an answer.

## Add a bounded retry loop

```yaml
- name: review
  steps:
    - name: review-change
      agentRef: {name: reviewer}
      inputs: [project-brief]
      outputs: [review-summary]
      outcomes: [approve, changes-requested]
  loop:
    when: {outcome: changes-requested}
    goto: brief
    maxAttempts: 2
```

When the outcome matches, the item returns to `brief` at most twice. Exhaustion becomes a visible blocked state for a
human rather than an endless loop.

## Add checks

First declare named commands on a Repository:

```yaml
spec:
  checks:
    unit-tests:
      command: npm test
      description: The repository's unit tests pass
  verification:
    requiredChecks: [unit-tests]
```

Then use the workflow's check or verification gate appropriate to your delivery flow. Checks run against the candidate
and produce evidence; an agent's claim that tests passed is not a substitute.

## Publish an approved result

A stage's `publish.effects` list controls external effects:

```yaml
- name: ship
  gate:
    type: human-approval
    approvers: [{role: ops-lead}]
  publish:
    effects:
      - type: pullRequest
        draft: true
```

Other registered effects are `issue`, `prReview`, and `reply`. The repository and source must permit the corresponding
operation and credentials. Start without publication effects, prove the artifacts and gates, then add one.

## Apply and test your workflow

Put related resources in your own Kustomize overlay, then:

```bash
kubectl apply --dry-run=server -k overlays/dev
kubectl apply -k overlays/dev
kubectl get workflow guided-review -o yaml
```

Create a non-publishing WorkItem first. Inspect the produced artifact, reject the gate once to verify feedback, then
approve it. Add source synchronization or publication only after this path behaves as intended.

See the [Workflow reference](stage-blocks.md) for step fields, fan-out, checks, and publication options.
