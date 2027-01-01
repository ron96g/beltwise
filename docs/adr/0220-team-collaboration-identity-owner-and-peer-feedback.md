# ADR-0220: Team collaboration — OIDC identity, one accountable owner, and peer feedback on work items

- **Status:** Accepted (implemented in item M45) — amended by ADR-0221 (peer feedback threads removed; OIDC identity, one owner and gate approvers kept) and by ADR-0223 (IdP groups map to internal roles through `RoleMapping` CRs; the `Principal` gains `roles`, which authorize SAR and gate approvers while raw groups stay for display/audit)
- **Date:** 2027-01-01
- **Supersedes:** ADR-0056 (owner-led peer feedback, reshaped for v2)
- **Builds on:** ADR-0197 §4 (OIDC identity and `SubjectAccessReview` scoping, delivered here as T1), ADR-0192 (the
  login page, whose stub sign-in becomes the real OIDC sign-in), ADR-0009 and ADR-0025 (auth-ready, postponed auth),
  ADR-0135/0142 (`Principal` seam, console write routes, Rivet as the caller), ADR-0123/0140 (inline `Feedback`
  notes delivered to runs), ADR-0191 (the agent `Discussion`), ADR-0169 (the MCP server, later)
- **AGENTS.md:** rule 8 (human in the loop), rule 9 (auth-ready), rule 22 (every kind is a CR)

## Context

The console is single-user: every action is recorded under `console (unauthenticated)`, the login page is a visual
stub, and there is no notion of who owns a work item or who else may contribute to it. Teams want a collaboration
platform: a developer owns an item, teammates read it, review its work, and leave feedback comments on that item — the
plan, the design, the artifacts — without being able to steer agents or approve gates silently.

Three existing concepts must not be conflated: `Feedback` (an inline note delivered to the next agent run),
`Discussion` (a human's live chat with an agent) and `Approval`/`Clarification` (workflow decisions). Human-to-human
peer discussion has a different lifecycle: it is advisory until the accountable owner accepts it.

ADR-0056 already described this model for v1 but left authentication as an unaccepted prerequisite and assumed v1
kinds (`User`, `Role`, `Squad`, per-item collaborators). In v2 identity comes from OIDC and authorization from
Kubernetes RBAC (ADR-0197 §4); this ADR supersedes ADR-0056 and defines the first slice.

## Decision

### 1. Identity first: OIDC login and scoped access (ADR-0197 T1)

- The console server authenticates users with **OIDC** (authorization code + PKCE; issuer, client id and a
  `secretRef` for the client secret are configuration). A session is kept server-side; `/login` keeps the ADR-0192
  scene and timeline, and its stub submit is replaced by the real sign-in; unauthenticated routes redirect to
  `/login`; logout clears the session.
- The control plane's UI listener verifies the token (JWKS, issuer, audience, expiry) and builds a
  `Principal {subject, email, groups}`. Every UI route and stream is scoped to the target namespace by a
  `SubjectAccessReview` for that principal (user + groups) against the shipped `factory-viewer` and
  `factory-operator` ClusterRoles; the console never trusts a client-supplied namespace or display name.
- Actor identity and timestamps are **server-attributed** from the `Principal` on every write, including generic
  resource writes, Rivet and the MCP server acting as the caller. The runtime-facing listener is unchanged
  (run-scoped tokens, never OIDC).
- **Role-based gate approvers are enforced**: any authenticated user with namespace access whose groups/roles match a
  gate's approver roles can decide the `Approval`; the decision records the real `Principal`. Ownership grants no
  gate authority by itself, and a collaborator who lacks the approver role cannot decide a gate.
- An explicit loopback-only unauthenticated mode keeps the current single-user behavior for local use, but
  **collaboration is disabled in it**: no owner assignment, no peer threads, no claims about who someone is.

### 2. One accountable owner; collaborators are everyone with access

- A `WorkItem` has at most one human **owner**, recorded on the item as a typed principal snapshot
  (`spec.owner {issuer, subject, email, displayName}`; no `User` kind is introduced — the OIDC IdP is the directory and
  snapshots survive a user's later departure). Human-created items default to their authenticated creator; synced and
  existing items stay unassigned until an authorized human claims them; never guess an owner from a source username
  or an agent identity. Ownership is not a Kubernetes `ownerReference` (deleting a user never deletes the item).
- Claim, assignment and transfer are explicit, authorized, optimistic-locked and audited (the acting `Principal` and an
  event/entry record the change; history is preserved). Ownership never grants namespace access or a gate-approver
  role.
- **No per-item collaborator list**: every authenticated user with access to the item's namespace is a collaborator.
  Viewers read the item's phases, artifacts, evidence, runs and transcripts; operators (or roles permitted by the
  route) write; anyone with access may comment in peer threads and open a `Discussion`/Rivet conversation as
  themselves. The namespace RBAC boundary (T1) is the access control; the owner is accountability, not a gatekeeper.
- Only the current owner accepts or rejects peer feedback; administrative recovery may transfer ownership but never
  impersonate an owner's decision. Agents, source sync and machine tokens can never act as the owner.

### 3. Peer feedback: durable threads, owner disposition, safe delivery

- Introduce the runtime kind **`FeedbackThread`** in the item's namespace, owned by its `WorkItem` through
  `metadata.ownerReferences`. It is distinct from `Feedback` (notes materialized for agent runs), `Discussion` (agent
  chat), `Approval`/`Clarification` (gates) and `Explanation` (agent answers).
- Human-written `spec`: `workItemRef`; an immutable target (the item, a stage, or an artifact by typed reference + UID
  + content digest, with an optional quote/section anchor); append-only `entries` (comments and replies, author and
  time server-attributed) and `decisions` (owner accept/reject with rationale; acceptance also states the exact
  incorporation instructions and the revision route — plan revision, design revision or item note). Threads start
  open; a resolved thread stays readable and replyable; a new suggestion after a decision is a linked new thread;
  corrections are new entries, never edits to history. Mutations carry the resource version and an idempotent request
  id.
- Admission validates same-namespace references, append-only history, immutable target/kind and that a decision comes
  from the current owner (revalidated at commit against a concurrent transfer), with machine callers refused. The
  `FeedbackThread` controller writes `status` only: stale-target reasons (artifact superseded or target revision
  moved), disposition, the queued revision identity, the run that consumed it and the regenerated artifact — so the
  console can link **queued → delivered → reviewed result**.
- **Open or rejected discussion never enters agent prompts**, does not block progress and never answers a required
  decision or approval. **Accepted instructions** are queue entries: they wait for an existing safe human stop (no
  active agents, checks or publication effects), never mutate active or already-created `AgentRun`s, and hold
  advancement past the affected evidence until materialized, applied and the regenerated result passes the existing
  reviews and gates. Acceptance races a gate decision or run creation are serialized through the same
  revision/advancement guard; a stale gate or restart cannot bypass pending accepted input.
- Delivery reuses the existing input path: accepted decisions are materialized as bounded, pinned, untrusted
  human-provided input (recording thread/decision ids, owner, target evidence and route) delivered once to the next
  relevant run (through the `Feedback` submission or a registered input producer), recorded in the run's provenance;
  retries reuse the pinned snapshot; later decisions create a new revision; compatible queued decisions coalesce
  under a deterministic application identity (item UID, target revision, ordered decision ids, round) so retries
  cannot create duplicate revisions. A stale target is refused — the owner re-anchors on the current version, never a
  fuzzy carry-forward. Conflicting routes/instructions require owner resolution.
- **First slice targets**: plan and pre-construction design feedback (the ADR-0056 route). Item-level discussion is
  allowed, but acceptance must pick a supported route (re-run the producing plan/design stage through the existing
  restart/feedback paths); feedback on already-approved upstream work requires the existing amendment/restart path or
  a follow-up item. Inline artifact notes (M29) remain the quick path to the next run; code review feedback on a pull
  request stays on the forge (M37). Mentions, notifications, peer quorums, live co-editing and forge comment sync are
  out of scope (outbox seam only).

### 4. Console, ports and wiring

- The console shows the owner on the item header with claim/assign/transfer for those permitted, the signed-in user
  and logout, and a **peer feedback panel** (alongside the item and its targeted artifacts): threads with
  author/time, the exact reviewed revision, replies, stale warnings, owner accept/reject with rationale and a route
  preview, and links to the consuming run and regenerated artifact. The visual language distinguishes peer threads
  from inline `Feedback` notes and agent `Discussion`.
- UI-listener write routes for threads/comments/decisions and claim/transfer sit behind the `Principal` and
  authorization checks (viewer read, operator/owner write as appropriate); SSE and all reads are namespace-scoped;
  Rivet, `Discussion` and later MCP act as the caller. There is no anonymous actor on a collaboration-enabled
  console.
- Ports stay small and role-specific (interface first, rule 2): `Authenticator` (request → `Principal`),
  `Authorizer` (principal, verb, resource incl. namespace), ownership commands, `ThreadStore`/`Disposition` and an
  accepted-input query/application seam; implementations are registered and wired only in the composition root.
  Validation lives in admission and the controller writes status; the engine reuses its existing planning/restart
  and gate-binding paths rather than a second workflow engine.

## Plan (item M45, slices in order)

| Slice | Delivers |
|---|---|
| M45.1 | OIDC sign-in replacing the M42 stub; session, logout, redirect; `Principal` on the UI listener; `SubjectAccessReview` scoping of every route/stream; server-attributed actors; enforced gate approver roles; explicit loopback unauthenticated mode with collaboration disabled |
| M45.2 | `spec.owner` on `WorkItem`; creator default for manual items; claim/assign/transfer audited; owner shown in the console; ownership neither grants access nor approver roles |
| M45.3 | `FeedbackThread` CRD + controller + admission; append-only entries and owner decisions; stale-target detection; accepted-input queue and safe-stop delivery pinned to runs; serialization with gates/restarts |
| M45.4 | Console peer feedback panel on the item and artifacts; thread/reply/accept/reject/claim/transfer write routes; queued → delivered → result links; namespace-scoped reads and live updates |

## Amendments (M45 implementation)

- **Durable applied record.** An application is applied when the WorkItem's `status.appliedPeerApplications` contains
  its deterministic application id. The record is written by the WorkItem controller when it handles the application's
  restart (`peer-<id>`) or observes a live run consuming the pinned Feedback, and it is never cleared or derived from
  `status.restartHandled` or live runs. A later peer round, human restart or auto-rebase therefore cannot re-queue an
  already-applied decision or livelock the item (plan→plan, design→plan, and a human restart after delivery all leave
  earlier applications applied).
- **Reviewed-entry marker.** A decision stores `reviewedEntryCount` and `reviewedThroughEntryId` (the entries the owner
  had seen when deciding, captured under the decision lock); the console echoes the thread's `resourceVersion` so an
  acceptance cannot silently skip an unseen reply. Accepted input contains only those entries — a reply appended in the
  same second as the decision is never delivered.
- **Conflict resolution in one write.** When the owner resolves a route conflict with `resolution: supersede`, the
  winning decision records the losing thread names in `supersedes`; the losers' superseded state is derived from that
  record (and their status is written by the controller). There is no second mutation that could fail partially and
  leave both routes accepted.
- **Instructions are never truncated.** Accepted input renders every thread's accepted instructions first (with its
  identifiers and validated route/stage/step); overflow cuts only the rationale and reviewed comments with a stated
  cut. If all instructions do not fit, a coalesced application splits into single-thread applications, and a single
  thread whose instructions cannot fit is refused at acceptance time with a 400 (the single-thread input is rendered
  during the decision, so multi-byte instructions that pass the CRD character limit but exceed the byte bound never
  become an undeliverable queued application); any later overflow still fails visibly with an error instead of
  reporting a truncated delivery.
- **Fields written only through the console.** Shipped `ValidatingAdmissionPolicy` guards deny direct collaborator
  writes to `WorkItem.spec.owner`/`spec.restart`, `Approval.spec.decision`/`decidedBy`/comments/checked criteria and
  `Clarification` answers, on both CREATE (pre-set/pre-decided/pre-answered objects) and UPDATE (field change
  detection requires the fields to be unchanged); the manager service account rendered by `config/default` — the
  `controlplane-` namePrefix and `controlplane-system` namespace applied by kustomize produce
  `system:serviceaccount:controlplane-system:controlplane-controller-manager` — is the only legitimate writer, with
  cluster administrators (`system:masters`, `kubeadm:cluster-admins`) as the documented break-glass boundary (a
  host-run `make run` with such an admin kubeconfig keeps working). `FeedbackThread` has no human RBAC write and its
  history/shape is guarded by a fail-closed policy.
- **An accepted route whose stage disappears before delivery.**
  The route is validated against the item's workflow at acceptance, but the workflow may change before the restart is
  handled. When the engine ignores a `peer-<id>` restart because its stage or step is no longer in the workflow, it
  records a visible, non-retryable failure in `WorkItem.status.peerApplicationErrors` (application id, threads, route
  stage, message), sets the `PeerFeedback` condition to `False`/`PeerRouteUnavailable` and an item message naming the
  problem and the recoverable path. The application is never marked applied and never retried, but it **no longer
  holds** advancement, gate decisions or restarts; the owner re-anchors a new thread on the current workflow (or
  restarts the item), which proceeds normally. An ignored restart for an unknown stage/step is the only case where a
  peer restart is consumed without recording applied.
- **Restart reason is guarded too.** The WorkItem guard compares `spec.restart.id`, `stage`, `step` and `reason`, so a
  direct collaborator edit cannot inject a restart message either; title-only/other unguarded edits pass.
- **Guards use the shared lock and a per-item Lease.** Thread decisions and ownership transfers acquire a per-item
  Kubernetes `Lease` (cross-process) under the in-process mutex; gate decisions, restarts, rebase/auto-rebase and policy
  approvals share the lock and check the pending accepted input, which now holds until the durable applied record (or a
  restart request) takes effect.

## Consequences

- Conversations with teammates become a first-class, audited part of a work item, while authority stays where it was:
  one owner accepts guidance, gates are decided by approvers (human roles or an `ApprovalPolicy`), and the factory
  never acts as a person.
- An OIDC provider becomes a deployment dependency; local development needs a dev issuer (e.g. Dex) or the documented
  loopback unauthenticated mode, where collaboration is unavailable.
- Every UI route, stream, Rivet tool and later MCP tool must be audited for scoping; tests prove cross-namespace
  reads/writes and non-owner decisions are refused.
- ADR-0056's `User`/`Role`/`Squad` resource model and per-item collaborator list are not carried forward; identity is
  OIDC claims + Kubernetes RBAC groups and collaborators are namespace access. `FeedbackThread` and accepted peer
  input are reshaped to v2 KRM resources and ports. ADR-0197's T1 is delivered here; T2–T5 (tenant namespaces, data
  isolation, quotas, tenant switcher) remain a later increment.
- M42's visual login page is already proven (AC-M42-1..5); this item wires its form to real authentication and keeps
  the scene behavior unchanged.

## Acceptance criteria

Numbered criteria live in `acceptance/criteria.yaml` as `AC-M45-1..8` (auth, scoping, owner, threads, disposition,
safe delivery, non-leakage, console/loopback) and are verified before M45 is marked done.
