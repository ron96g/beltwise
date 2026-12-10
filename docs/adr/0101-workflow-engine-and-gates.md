# ADR-0101: The workflow engine and gates

- **Status:** Accepted
- **Date:** 2026-11-28
- **Extends:** ADR-0099 (two-plane architecture), ADR-0003 (factory loop), ADR-0027 (gate evidence)

## Context

v1 implements the AI-DLC loop and its gates in TypeScript controllers. v2 moves reconciliation to Go (ADR-0099 §2) and
needs its own engine: a workflow definition compiled into stages, gates that route an item, and durable
human-in-the-loop. This records the model delivered as M2.

## Decision

### 1. A workflow is a definition, compiled to stages

`Workflow` (a definition CRD) is phases → stages. The compiler flattens the phases into an **ordered stage list** and
rejects malformed definitions (no stages, duplicate names). Stages are addressed by name; declaration order is the
default route.

### 2. Three gate types

- **`automated`** — no human; advances to the next declared stage.
- **`decision`** — routes on the outcome the stage's run reported (`routes[outcome]`).
- **`human-approval`** — creates an `Approval` and suspends the item; `onReject` routes a rejection.

A gate with no matching route ends the item.

### 3. The `WorkItem` engine is level-triggered and idempotent

The `WorkItem` reconciler walks **one step per reconcile**: enter the first stage; at the current stage, handle the
gate, run the agent step, or advance. Every child has a **deterministic name** (`<item>-<stage>-r<round>`), so
re-reconciling creates no duplicates (AGENTS.md rule 6).

### 4. Durable human-in-the-loop

`Approval` and `Clarification` are runtime CRs. **Humans write `spec`** (the decision, the answers); **controllers
write `status`** (`Pending`/`Approved`/`Rejected`, `Open`/`Answered`). The item suspends (`AwaitingApproval` /
`Blocked`) and never waits inside a process. A run that reports questions creates a `Clarification`; answering it
resumes the item.

### 5. Outcomes come from runs

`AgentRun.status.result` carries the run's structured **outcome** and **questions**, taken from the (untrusted) finish
payload and validated by the controller. A `decision` gate routes on the last outcome the item's stage reported.

## Consequences

- The loop is data: a new flow is a `Workflow` CR, not code.
- Gates are durable resources, so an item survives a control-plane restart while a human decides.
- The outcome vocabulary is shared with the gate routes; a `decision` gate that names no route ends the item.
- The engine is covered by acceptance criteria AC-M2-1…AC-M2-7 (`acceptance/criteria.yaml`).

## Alternatives considered

- **An in-process gate wait.** Rejected: rule 6 forbids waiting for a human inside a process.
- **Gates as code.** Rejected: a flow change would be a code change (rule 4).
- **A single `Approval` kind for questions and decisions.** Rejected: a question and a decision have different
  semantics and different humans.
