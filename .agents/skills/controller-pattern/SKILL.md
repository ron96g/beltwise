---
name: controller-pattern
description: >-
  How to write a reconciling controller in the beltwise Go control plane: level-triggered, idempotent,
  conditions, deterministic names, Lease for cross-process coordination, durable human-in-the-loop, requeue/backoff.
  Use for WorkItem, AgentRun, Workspace, CheckRun, Clarification, Approval, Outbox and SourceSync controllers.
---

# Controller pattern (AGENTS.md rule 6, ADR-0099, inherited ADR-0005)

A controller is a loop that drives the observed state toward the desired state. It is **level-triggered**: it must be
correct no matter how many times it runs.

## Rules

1. **Reconcile the whole object.** Read `spec`; compute the desired children/state; write the difference. Never rely on
   an event's payload or on "what changed".
2. **Idempotent side effects.** Child resources have **deterministic names** derived from the parent (e.g.
   `<run>-r<round>`). Creating an existing object is not an error — use `CreateOrUpdate`/get-then-create.
3. **Only controllers write `status`.** Write it through the status subresource, at the end, in one update. Record
   `observedGeneration` and conditions.
4. **Never block on a human.** To wait, create a durable `Clarification`/`Approval` and return. Resume when it is
   answered (watch/predicate on the child).
5. **Cross-process coordination uses `Lease`**, not a bespoke lock (supersedes ADR-0062). Fence status writes with the
   lease: a holder whose lease expired must not overwrite the result of the run that now owns the object.
6. **Requeue deliberately.** Return an error for a retryable failure (exponential backoff); use `RequeueAfter` for a
   poll; return success when converged. Repeated failures become `Warning` events (visible control-loop errors).
7. **Outbound effects go through the outbox** (rule 7). A reconciler creates an `OutboxMessage`; the outbox controller
   delivers it.
8. **Owner references** express ownership and drive cascade GC. Don't hand-roll deletion.
9. **No `switch` over kinds/types** (rule 4). Register evaluators/handlers.

## Skeleton

```go
func (r *AgentRunReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
    var run v1alpha1.AgentRun
    if err := r.Get(ctx, req.NamespacedName, &run); err != nil {
        return ctrl.Result{}, client.IgnoreNotFound(err)
    }
    // 1. observe  2. compute desired  3. act idempotently  4. write status once
    return ctrl.Result{}, nil
}
```

## Checklist (copy into your summary)
- [ ] Correct on repeated runs (level-triggered, idempotent)
- [ ] Deterministic child names; owner references set
- [ ] `status` written once, via the subresource, with conditions + `observedGeneration`
- [ ] No in-process human wait; durable `Clarification`/`Approval`
- [ ] `Lease` for cross-process coordination; fenced status writes
- [ ] Outbound effects via the outbox
- [ ] Retryable errors returned; `RequeueAfter` for polls; `Warning` events on repeated failure
- [ ] Tested: converges, is idempotent, and recovers from a mid-reconcile restart
