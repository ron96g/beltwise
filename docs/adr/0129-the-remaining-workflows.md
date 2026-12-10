# ADR-0129: The remaining workflows — publish effects, the last gate types, and a review checkout

- **Status:** Accepted; §5 (the item completes independently of its publication's delivery) superseded by ADR-0162
- **Date:** 2026-11-29
- **Extends:** ADR-0117 (the real planning workflow), ADR-0113 (artifacts), ADR-0084 (ticket publication),
  ADR-0104 (the outbox and source sync), ADR-0122 (the run checkout)
- **Delivers in part:** ADR-0117 §7's deferred retrospective workflow

## Context

v1 has five workflows. Only `factory-plan` was re-authored to the v2 `Workflow` schema (ADR-0117 §6). The other four —
`story-refinement`, `pr-review`, `servicedesk`, `factory-retrospective` — still exist as **v1-shaped definitions**: an
`artifactRef` wrapper around every input/output, a top-level `trigger` and `humanInput`, a stage `sets`, a
`routes.*.block`, and `publish`/gate types the v2 CRD does not have. They pass `tools/validate.py` (which is lenient),
but they **cannot be applied as custom resources**: the Workflow CRD is fully typed (`phases` + `unitExecution`).

Porting them needs three small mechanisms v2 lacks, and a decision about the seams ADR-0117 §7 deferred.

## Decision

### 1. A publish effect is a registered type in a list, not a fixed field

A stage's `publish` becomes a **list of effects**, each a registered type (rule 4):

```yaml
publish:
  effects:
    - type: pullRequest        # from the item's exported commit
      draft: true
    - type: issue              # create a ticket from an artifact
      artifactRef: ticket-draft
      reviewStage: story-review
      targetRef: { name: jira-main }
```

The built-in effects are `pullRequest` (unchanged: a draft PR from the item's exported commit), `issue` (create a
ticket from an artifact), `prReview` (post a pull request review from an artifact) and `reply` (post a service-desk
reply from an artifact). An effect type with no registered implementation is rejected at **compile time**, exactly like
a gate type (ADR-0117 §5) — a workflow never reaches the engine with an effect nothing can deliver.

The engine still only **enqueues** an `OutboxMessage` (rule 7): it builds the standard message (a deterministic key per
item/stage/round, the source, the external id, the owner) and the effect supplies the **action** and the **payload**;
the outbox delivers it through the handler registry. An effect that names a `reviewStage` is enqueued only after that
stage's human gate approved (ADR-0117 §5, ADR-0084).

### 2. `ticket-publication` and `retrospective-review` are gate types

Two more human gates are registered (rule 4), both mapping to the **Approval** behaviour: `ticket-publication` (the
service desk's publication review) and `retrospective-review` (the retrospective's proposal challenge). The
**publication** is the stage's `publish` effect, so the gate carries only the human criteria and approvers — there is no
`publication:` block inside the gate.

### 3. An item may pin the revision its runs review

`pr-review` reviews a pull request **read-only at its pinned head**. `WorkItem.spec.revision` names the revision the
item's runs start from (a pull request's head); the run's base resolves to it (ADR-0128: the item's candidate when one
exists, else `spec.revision`, else the workspace's pinned base). A review changes nothing, so it exports nothing.

### 4. The policy seams stay deferred

`trigger`, `humanInput`, `sets` and `routes.*.block` (ADR-0117 §7) remain seams. The four workflows are re-authored to
the v2 schema **without** them: the service desk's `needs-info` outcome becomes a normal route to `respond` (the reply
asks for the missing information), and `sets`/`trigger` are dropped as redundant with the Source's `defaults`. Their
consumers (blocking a human-input channel, setting an item's phase from a stage, monitor triggers) are later
increments.

### 5. The four workflows run end to end

Each is re-authored to the v2 schema, applied as a `Workflow` CR, and run end to end against the demo repository with
the real provider — the external publication delivered through the outbox (a connector is mocked in the demo, as the
`ship` stage's pull request already is). `factory-plan.yaml` is updated to the new `publish` shape.

## Consequences

- A workflow's outbound effects are **data** (a list of registered types), so a new effect needs no engine change.
- The last two gate types are registered; every v1 workflow now has a v2 counterpart.
- `pr-review` reviews a real revision; a review never mutates the code.
- Deferred, with a consumer named: `trigger`, `humanInput`, `sets`, `routes.*.block`, and the issue-proposal and
  monitor loops.

## Alternatives considered

- **Keep `PublishSpec` a fixed set of typed fields.** Rejected: rule 4 — a new effect would edit the engine.
- **Express `ticket-publication` as `human-approval`.** Rejected: the type names the factory's meaning; registering it
  is one line and keeps the workflow readable.
- **Implement `trigger`/`humanInput`/`sets`/`block` now.** Rejected (rule 13): each is a mechanism with no consumer
  until a later increment; the workflows run without them.
