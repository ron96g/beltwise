# ADR-0133: The console, usable — restart, phase → stages, live updates, collapsible cards

- **Status:** Accepted (§1 amended by ADR-0138; §2's "never decides a gate" framing superseded by ADR-0135)
- **Date:** 2026-11-30
- **Extends:** ADR-0101 (the workflow engine), ADR-0105 (the read-only dashboard), ADR-0106 (the auto-refresh, which
  this replaces), ADR-0109 (the server-side read seam), ADR-0112 (the phase-centric item view), ADR-0113 §1
  (supersession), ADR-0117 §3/§4 (steps and loops), ADR-0123 §3, ADR-0130 §3 and ADR-0131 (the console's write routes)
- **Inherited from:** the v1 reference implementation (`../software-factory`): `restartPending`/`restartItem` in
  `web/src/core/runtime/controllers/workitem.ts`, `web/src/app/api/workitems/[name]/restart/route.ts`

## Context

The console's UX is poor. An operator cannot restart a stuck or failed item (v1 could), the phase row shows a phase's
artifact but not its stages and steps, the views re-render on a 5-second poll (latency, wasted load, and a timer per
widget), and every card of the item detail is always expanded.

## Decision

### 1. Restart is a spec request the engine handles exactly once

`WorkItem.spec.restart { id, stage? }` (typed, `id` required) is a human's request; `status.restartHandled` records the
last id the engine handled. The WorkItem reconciler checks for a pending restart **before** the terminal-phase return,
so a restart also revives a `Failed` (or `Done`/`Closed`) item. Handling it:

- resolves the target stage (`restart.stage`, default the workflow's first stage); an **unknown stage** records a
  `Warning` event `RestartIgnored`, marks the id handled, and changes nothing else;
- labels the item's children of the target and every later declared stage
  `factory.ai-dlc.io/restart-superseded=<id>` with a labels-only merge patch: AgentRuns, Artifacts (by `spec.stage`),
  CheckRuns (by the new `factory.ai-dlc.io/stage` label the engine now sets, with a name-prefix fallback), and the
  **open** Approvals and Clarifications (a decided approval or an answered clarification is a human's record and stays
  as it is). Nothing is deleted;
- recomputes the candidate commit from the newest **live** run's export (so a later run starts from the code the
  surviving stages produced, ADR-0127), clears `lastCheck`, records the id and re-enters the stage with `round + 1`.

Every step is idempotent, so a reconcile that fails half-way converges. `factoryv1.IsSuperseded(labels)` is the one
predicate for "history" (newer-artifact supersession, ADR-0113 §1, or a restart), and every engine read honours it:
`newestArtifact` (inputs, manifests, publish), the loop bound (`stageVisits` counts only live rounds, which is how v1's
retry/loop counters reset), the Unit ledger (runs/artifacts/checks), and `reviewApproved`. Deterministic names include
the round, so a fresh round creates fresh children; an approval of a superseded round is never read by the engine, and
the Approval controller projects a superseded approval's phase as `Superseded`, so even approving it later advances
nothing. **Reshaped from v1** (rule 20): v1 found an artifact's stage through its producing run and reset ad-hoc
`retries`/`loopExhausted` fields; v2 reads `Artifact.spec.stage`, records the check's stage as a label, and derives
every counter from live children instead of storing one. v1's `supersedeFrom` (a workflow switch) is not ported.

### 2. The restart route is the console's fourth write route

`POST /api/v1/workitems/{name}/restart` (body `{stage?}`) on the **UI listener only** (SEC-15/16) depends on a narrow
port (ISP, rule 1), like `SyncTrigger` (ADR-0131):

```go
type Restarter interface {
    Restart(ctx context.Context, namespace, item, stage string) (id string, err error)
}
```

The adapter (`internal/restart.Requester`) validates the stage against the item's `Workflow`, generates the id
server-side and merge-patches **only** `spec.restart`. Answers: 202 `{id}`, 404 unknown item, 400 unknown stage, 405
non-POST, 503 without the port. It is wired only in `cmd/main.go`.

**Why it does not violate rule 8.** The route writes a human's input into `spec` (rule 5), never `status`, and the
engine — not the route — decides what happens. A restart can only send work **back**: it supersedes the open gates of
the restarted stages, so it can never approve, reject, answer or publish, and the item must pass every gate again. It
is the same class as feedback (ADR-0123 §3): a human steering the agent's work, not a decision. The Next proxy's POST
allow-list gains exactly `api/v1/workitems/{name}/restart` (length 5, `path[4] === "restart"`).

### 3. The item detail shows a phase's stages and steps

The item detail gains `stages[]` (workflow order): `{name, phase, state, gateType, gateState, steps[]}` with state
`pending | active | waiting-at-gate | done | failed | superseded`, derived per read from the item's status and its live
children (nothing stored); `steps[]` are a stage's declared steps (or the stage itself for an agent stage, or one per
Unit) with each step's latest live run, phase and outcome. Runs, checks, approvals and clarifications carry a
`superseded` flag. Selecting a phase renders each of its stages as a card (status badge, gate, steps); a step opens the
existing run inspector, the stage name opens the existing stage drawer. The phase's main artifact stays.

### 4. Live updates: SSE fed by the manager's informer cache

`GET /api/v1/events[?item=]` on the UI listener is a Server-Sent Events stream behind an `EventStream` port
(`Subscribe() (<-chan ChangeEvent, func())`). The adapter (`internal/changefeed`) registers event handlers on the
manager's **shared informer cache** for WorkItem and its children (a Kubernetes watch — no extra API-server polling) and
fans out `{type, kind, name, namespace, item}` notices (no spec, status or secret); the handler filters by the request's
namespace and the optional item, and sends a `ready` event and heartbeat comments. A notice is a hint to re-fetch; a
slow subscriber may drop one. The browser subscribes through the Next seam (`/api/ui/api/v1/events`, streamed, never
buffered; ADR-0109 §3) with an `EventSource`, reconnects with exponential backoff, and on a change calls
`router.refresh()` (the page's server-side read re-runs) — debounced, and only for the item's own changes on an item
page. The interval auto-refresh (ADR-0106 §1: `RefreshControl`, `RefreshToggle`, `lib/refresh.ts`, the navbar counts'
`setInterval`) is removed; a **Live / Paused** indicator remains.

### 5. Collapsible cards

Every item-detail panel and stage card has a fold toggle; the state is persisted in `localStorage` per item and card
(`factory.fold.<item>.<card>`). Defaults: completed (and pending/superseded) stages folded, the active, waiting or
failed stage expanded; panels expanded.

### 6. Failures are visible

The engine already fails an item whose AgentRun or Workspace failed (verified on a live cluster: an item whose run
failed with `no model provider maps "tier:coding"` is `Failed`); the console showed `Running` only because it did not
surface the reason and re-rendered on a poll. Two gaps are closed, keeping the existing convention (a failed child →
phase `Failed`, the reason in `status.message` and the `Ready` condition; Restart revives it, §1):

- the item's message now **names the failed child** — `agent run <name> failed: <reason>` (for a Unit attempt,
  `unit <id>: …`), taking the reason from the run's message or, when only the condition carries it (the run
  controller's `setPhase`), from its `Ready` condition; a failed Workspace already reads `repository <name>: <reason>`;
- the item detail gains `failures[]` — every failed **live** AgentRun and CheckRun (with its stage) and failed
  Workspace with its reason (status message, else the `Ready` condition's) — and the console renders the item's own
  failure and each failed child as red alerts at the top of the item, on the affected stage card (expanded by default),
  and in the run inspector.

### 7. The data-plane backend is visible

The console must never let simulated runs pass for real ones. `GET /api/v1/status` on the UI listener returns
`{dataPlane: {backend}}` — the backend **name** only (`fake`/`bwrap`; `unknown` when not wired), passed to the handler
as a plain value from the composition root (`--runtime-backend`). The header shows it as a badge beside the live status
(`fake` filled orange with a tooltip "no agent is ever executed — runs are simulated"; `bwrap` teal), and the run
inspector shows it next to the run's phase.

### 8. Review fixes

- **In-flight superseded runs stop.** The AgentRun controller fails a superseded run that has not started (reason
  `Superseded`) and, for one in flight, calls the run handle's `Cancel`, revokes its token and marks it `Failed`
  (`Superseded`). The engine never reads it (deterministic names carry the round; the Unit ledger and loop bound skip
  superseded runs), and an artifact a superseded run still delivers is recorded with the same restart label and never
  supersedes the live attempt's.
- **A transient error never consumes a restart.** A workflow that cannot be loaded or compiled returns the error and
  the reconcile is retried; only an unknown stage marks the id handled. The Restart route validates the stage against
  the **compiled** workflow (the engine's compiler).
- **Open questions** are the clarifications whose `status.phase` is not `Answered`; a check's stage is its
  `factory.ai-dlc.io/stage` label only (no name heuristic).
- **The change feed is namespace-scoped** (rule 9): the broadcaster drops notices outside the control plane's
  `--namespace`, and the handler filters by the request's namespace. A notice's kind comes from the scheme
  (`apiutil.GVKForObject`), so a new watched kind needs no edit (rule 4).
- **A run's session belongs to one AgentRun.** The bwrap backend records the AgentRun UID beside each run directory
  (outside the sandbox mount) and keys its in-memory handle by it; a directory or handle of another UID with the same
  name (a re-created item) is discarded, never inherited. A `factory.ai-dlc.io/run-session-cleanup` finalizer on the
  AgentRun reclaims the directory through the optional `RunReclaimer` port when the run is deleted.

## Consequences

- An operator can restart an item from any stage, including a failed one, and the history of the superseded attempt
  stays visible and is never read as current.
- The console updates within a reconcile of a change instead of every 5 s, and an idle console makes no requests.
- The write surface grows by one spec-only path on the UI listener; the RBAC grows by `update;patch` on the children
  the engine labels and `create;patch` on `events`.

## Alternatives considered

- **Delete the restarted stages' children.** Rejected: history is evidence; v1 labels too.
- **A `Restart` resource.** Rejected for now: one request per item at a time is enough, and a spec field keeps it on the
  item (as v1 did). A resource is a later seam if restarts need their own audit trail.
- **Poll the API server from the SSE handler.** Rejected: the manager already watches these kinds; the informers are
  the platform primitive (rule 20).
- **WebSockets.** Rejected: one-way notices fit SSE, which proxies as a plain streamed GET.
