# ADR-0162: Done means published

- **Status:** Accepted
- **Date:** 2026-12-01
- **Supersedes:** ADR-0129 §5 in part (an item completes independently of its publication's delivery; the outbox
  message is a separate resource)
- **Builds on:** ADR-0104 (the outbox), ADR-0156 (Blocked), ADR-0161 §7

## Context

ADR-0129 §5 let an item reach Done while its outbound effect was still being delivered — the `reply` effect was wired
with no connector able to deliver it, and the item completed anyway. In practice this hid failures: a console item's
pull request retried forever while the item read Done.

## Decision

1. **An item is never Done while one of its publications is pending or failed.** Ending an item goes through one
   path that keeps it **Waiting** ("waiting for publication …") until every live OutboxMessage it owns is Delivered.
2. **A publication that can never succeed blocks the item with the reason.** A handler marks such an error permanent
   (`outbox.Permanent`) — above all a target with **no registered capability** for the effect ("no reply publisher for
   source type X", "source type X cannot create issues", …), an invalid payload, or a forge rejection retrying cannot
   fix. The outbox controller fails the message at once; the engine blocks the owning item (even a Done one), naming the
   message, the action and the reason, shown in Action required.
3. **A restart acknowledges a failed publication**: it is superseded, no longer blocks, and the fresh round publishes
   again. Transient errors keep the bounded backoff.

```mermaid
stateDiagram-v2
  [*] --> Waiting: last stage routes to the end
  Waiting --> Done: every publication Delivered
  Waiting --> Blocked: a publication Failed
  Done --> Blocked: a publication Failed later
  Blocked --> Running: human restarts (failed messages superseded)
```

## Consequences

- A service-desk item, whose `reply` has no connector yet, is Blocked with "no reply publisher for source type …"
  instead of Done; it completes once a connector registers a ReplyPublisher.
- Tests and workflows can no longer treat enqueueing as completion.
