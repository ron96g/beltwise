# ADR-0104: The outbox and source sync

- **Status:** Accepted
- **Date:** 2026-11-28
- **Extends:** ADR-0099 (two-plane architecture), ADR-0101 (workflow engine and gates), ADR-0002 (resource model), ADR-0015 (secrets), ADR-0027 (gate evidence)
- **Inherited from:** the v1 reference implementation (`../software-factory`)

## Context

An item can be created by a human, but the factory's job is to turn **tracked issues** into work and to **write back** to
them. v1 does this with a `Source` definition, a connector registry and an **outbox** (ADR-0023's rule that outbound
effects are enqueued, never sent from a reconciler). M5 brings that to v2.

## Decision

### 1. `OutboxMessage` is a runtime CRD; effects go through it (rule 7)

`OutboxMessage` (group `factory.ai-dlc.io`, namespaced, status subresource) is a runtime kind:

- `spec { sourceRef?, externalId?, action, payload }` — written by a reconciler that wants an outbound effect.
- `status { phase: Pending|Delivering|Delivered|Failed, attempts, lastError, nextAttemptAt, result, conditions }` —
  written only by the `OutboxMessage` controller.

The **name is the idempotency key**, so enqueuing is idempotent (`AlreadyExists` is success). A reconciler never calls a
connector; it enqueues an `OutboxMessage`.

### 2. The outbox controller delivers through a handler registry (rule 4)

The `OutboxMessage` controller depends on an `Outbox` port (enqueue) and a **handler registry** keyed by `action`. A
handler receives the resolved `Source`, the external id and the payload, and returns a result. Delivery is
**at-least-once with a deterministic key**: a message is delivered once, recorded `Delivered`; a failure is retried with
exponential backoff and recorded (`attempts`, `lastError`, `nextAttemptAt`), then `Failed` after the cap.

### 3. Sources are definitions; connectors are registered

A `Source` is a **definition CRD** (`spec { type, connection, sync, mapping, defaults }`) resolved through a `Resolver`
port with a **Kubernetes-backed** resolver (superseded in part by `AGENTS.md` rule 22 — a file-backed resolver is not
acceptable). An `ItemFetcher` is registered per `type`; a `CommentPublisher` is the write
half. The `github` connector is the first implementation (HTTP against the `--github-api` base URL and
`connection.repo`, token from the `secretRef`); `connection.url` is for source types whose API is instance-scoped
(e.g. Jira).

### 4. Sync is an anti-corruption layer

A `SourceSyncer` fetches the source's items and **maps them to `WorkItem`s** (never lets a connector create a resource
directly): a deterministic name per `(source, externalId)`, `spec.externalRef`, and the source's `defaults`
(workflow, repositories). Re-syncing is idempotent (no duplicate item; an updated item updates its description).

### 5. Human-in-the-loop writes back through the outbox

When the engine raises a `Clarification` for a **synced** item on a **bidirectional** source, it enqueues a `comment`
`OutboxMessage` with the questions (idempotent key `<clarification>-questions`). The `comment` handler posts it through
the source's `CommentPublisher`. This is rule 7 end to end: the engine enqueues, the outbox delivers.

### 6. Deferred (seams, not decisions)

Reading replies back (clarification sync), webhooks, poll scheduling/backoff per source, `jira`/other connectors,
history import, and the full publication actions (pull requests, transitions) are **deferred**.

## Consequences

- Every outbound effect is a durable, observable, retryable resource (`kubectl get outboxmessages`), never a fire-and-forget
  call inside a reconcile.
- A labelled issue becomes a `WorkItem` with a stable external reference, so sync is idempotent across restarts.
- The connector registry keeps vendor code out of the core (rule 4); adding `jira` is a registration, not a branch.
- Secrets are referenced, never stored (rule 16): the connector resolves the token from the `secretRef`.

## Alternatives considered

- **Send comments from the reconciler.** Rejected: rule 7 — effects go through the outbox.
- **Let connectors create `WorkItem`s.** Rejected: an anti-corruption layer keeps vendor shapes out of the resource model.
- **A `Source` CRD now.** Deferred: definitions are file-backed in v2 (the resolver port keeps the choice open).
- **A webhook receiver now.** Deferred: poll is enough to prove the loop.
