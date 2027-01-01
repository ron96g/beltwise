# ADR-0221: Remove peer feedback threads; keep OIDC identity, one owner and enforced gate approvers

- **Status:** Accepted (implemented)
- **Date:** 2027-01-01
- **Amends:** ADR-0220 §2 (the owner-only peer disposition clause), §3 (peer feedback threads), §4 (the peer feedback
  panel and thread write routes), the thread-specific plan slices (M45.3, M45.4) and the thread-specific amendments;
  identity, one accountable owner and gate approvers are kept
- **Builds on:** ADR-0220 (team collaboration), ADR-0197 §4 (OIDC identity and `SubjectAccessReview` scoping), ADR-0056
  (owner-led peer feedback, whose thread half is withdrawn), ADR-0123/0140 (inline `Feedback`), ADR-0191 (agent
  `Discussion`)
- **AGENTS.md:** rule 8 (human in the loop), rule 9 (auth-ready), rule 13 (MVP first), rule 20 (refactoring is in scope)

## Context

ADR-0220 delivered team collaboration in four slices: OIDC identity and scoped RBAC (M45.1), one accountable owner
(M45.2), and human-to-human peer feedback threads with owner disposition and safe delivery (M45.3/M45.4). The peer
feedback thread implementation introduced a new runtime kind (`FeedbackThread`), its CRD, admission policies,
controller, peer-delivery reconciler, a thread store/admission/apply pipeline, status fields on `WorkItem`
(`appliedPeerApplications`, `peerApplicationErrors`), `PeerPending` guards across the engine and gate paths, UI routes
and a console panel, and a large set of criteria and tests.

That feature is not wanted in this form. The useful, load-bearing part of the collaboration milestone is identity,
scoped access, one accountable owner and enforced role-based gate approvers. Human-to-human threads duplicate
existing ways to leave feedback (inline artifact `Feedback` notes delivered to the next run, the agent `Discussion`,
and forge pull-request comments) while adding substantial surface area and delivery machinery that is not required.

## Decision

**Remove the peer feedback thread half of ADR-0220 and keep the rest.**

- Remove the `FeedbackThread` runtime kind and everything built only for it: the API types, generated deepcopy, CRD
  manifest, RBAC entries/markers, admission `ValidatingAdmissionPolicy`, `FeedbackThreadReconciler` and
  `PeerDeliveryReconciler`, the thread store/admission/apply/routes/port code, the owner-only peer disposition (the
  ADR-0220 §2 thread clause), the UI proxy allow-list entries and UI API routes (ADR-0220 §4), the console panel and
  navigation entry, the thread-specific amendments (durable applied record, reviewed-entry marker, conflict
  resolution, instruction bound, ignored peer restart), and the thread-specific status fields on `WorkItem`
  (`appliedPeerApplications`, `peerApplicationErrors`).
- Remove the `PeerPending` guards and peer-delivery wiring from the WorkItem controller, `ApprovalReconciler`, the
  gate decider, the restarter/rebaser and the composition root.
- Withdraw acceptance criteria `AC-M45-5`, `AC-M45-6` and `AC-M45-10`, and the thread-specific tests. Rewrite
  `AC-M45-7`, `AC-M45-8`, `AC-M45-9` and `AC-M45-11` to prove only the remaining identity, scoped RBAC, owner,
  gate-approver and loopback behaviour; keep `AC-M45-1..4` unchanged.
- Keep, unchanged in substance:
  - OIDC sign-in (authorization code + PKCE), the server-side session, redirect/logout and the explicit loopback-only
    unauthenticated mode (ADR-0197 T1);
  - the `Principal`, `SubjectAccessReview` scoping of every route/stream, server-attributed actors and the refusal of
    machine identities (`system:`);
  - one accountable owner on `WorkItem.spec.owner` with claim/assign/transfer, optimistic locking, audited
    `status.ownerHistory`, and no Kubernetes `ownerReference`; ownership grants neither access nor approver roles;
  - enforced role-based gate approvers (direct decide route and inline-feedback submit path);
  - the shared in-process mutex (serializing ownership changes and gate decisions in the UI listener) and the
    ownership store's per-item Kubernetes `Lease` (serializing owner transfers across processes); gate decisions do
    not take the Lease — they use the mutex and optimistic locking (`resourceVersion`), and approver checks do not
    depend on ownership;
  - the shipped `factory-viewer` / `factory-operator` ClusterRoles and the fail-closed admission policies guarding
    `WorkItem.spec.owner`/`spec.restart`, `Approval` decision fields and `Clarification` answers;
  - inline artifact `Feedback`, agent `Discussion`, `Explanation` and all other features.
- The `internal/collab` package is reduced to the shared concurrency primitives (the in-process mutex, the ownership
  store's per-item `Lease`) and the UI listener's client error kinds; the composition root wires ownership and gate
  adapters as before.

## Consequences

- Collaboration on a work item is identity plus accountability: a signed-in user with namespace access reads and uses
  the console, one accountable human owns the item, and a human with a gate's approver role decides the gate. There is
  no human-to-human thread kind, no peer disposition queue and no accepted-peer-input delivery path.
- Inline `Feedback` notes (delivered to the next run of the producing stage), the agent `Discussion` and the forge
  pull-request loop remain the ways a human leaves input for the factory.
- The shipped CRDs, RBAC and admission configuration no longer contain `FeedbackThread`; the `WorkItem` status drops
  the peer application fields. Existing clusters stop reconciling threads once the old resources are pruned.
- ADR-0220 remains the historical record of team collaboration; its §2 owner-disposition clause, §3, §4's thread
  panel/routes and the thread-specific plan slices and amendments are withdrawn here. ADR-0056's `FeedbackThread`
  model remains superseded and is not carried forward.
- T1 remains delivered; T2–T5 (tenant namespaces, data isolation, quotas, tenant switcher) stay a later increment.

### Cleanup on existing clusters

A plain `kubectl apply` of the new manifests does not prune objects that are no longer declared. On an existing
cluster, delete the old CRD (which removes its custom resources) and the two admission policies/bindings:

```sh
kubectl delete crd feedbackthreads.factory.ai-dlc.io
kubectl delete validatingadmissionpolicy feedbackthread-shape feedbackthread-history
kubectl delete validatingadmissionpolicybinding feedbackthread-shape feedbackthread-history
```
