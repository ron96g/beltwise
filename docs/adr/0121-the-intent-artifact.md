# ADR-0121: The work item's intent is an artifact, and stages communicate through artifacts

- **Status:** Accepted (§1 amended by ADR-0175: a new signal version when the intent changes)
- **Date:** 2026-11-29
- **Extends:** ADR-0113 (artifacts), ADR-0117 (the workflow), ADR-0118 (delivery), ADR-0114 (units)

## Context

The v2 extraction dropped the v1 **`signal`** artifact: nothing creates it. A stage that declares `inputs: [signal]`
(`factory-plan`'s `classify`) gets nothing (`stage input artifact not found; not delivered`), and a run's task is only a
generic stage instruction — `Complete the "plan" stage of this work item` (`internal/controller/workitem_controller.go`).

Live, the agents did the right thing and **refused**: the planner wrote *"the work item's intent was not available to
this planning run … I did not guess one"*, the architect *"No story or requirement text was attached"*, the developer
*"Blocked: I can't tell what to implement, so I made no code changes"*. The `signal` **`ArtifactType` already exists**
(markdown, *"Raw input: manual intent, issue, or monitoring feedback. Carries its source."*) — only its **producer** is
missing.

The intended model is that the stages of a workflow are run by **different agents that communicate only through
artifacts**: the work item's intent is the entry artifact, and each stage reads its inputs and writes its outputs.

## Decision

### 1. Every work item has a `signal` artifact

The factory creates a **`signal`** artifact from the item's intent — its `title`, `description`, `context` and
`sourceRef` (and `externalRef` when synced) — **idempotently**, with a deterministic name, owned by the item. It is the
item's **entry artifact**: the raw request the workflow's first stage reads.

### 2. Stages communicate only through artifacts

A stage declares its `inputs` (ArtifactType names); the engine delivers those artifacts to the run as **files + a short
index** (ADR-0118 §4), and the agent reads them. Downstream stages read the upstream stages' outputs. The run's task
stays a **minimal stage instruction** — the intent and context travel as **artifacts**, never as a prompt.

### 3. A declared input that is missing is visible

When a stage declares an input the item has not produced, the run proceeds **without** it, but the fact is recorded (a
run note / item condition) — never silently assumed.

## Consequences

- Agents get the item's intent (the `signal` artifact) and each other's outputs, so they can do the actual work —
  without a shared prompt or conversation.
- The workflow is data: an item flows `signal → plan → design → implement`, each stage reading the previous artifact.
- The item's intent is one resource, not a special case in the prompt builder.

## Alternatives considered

- **Put the item's intent in the run's task (v1's prompt).** Rejected: the model is artifact-mediated stages; the task
  stays a stage identity.
- **Let the source syncer create the `signal` only for synced items.** Rejected: a manual item needs one too — the item
  controller ensures it for **every** item.
