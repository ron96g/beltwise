# ADR-0102: Workspace lifecycle and read-only code tools

- **Status:** Accepted
- **Date:** 2026-11-28
- **Extends:** ADR-0099 (two-plane architecture), ADR-0021 (Workspace resource), ADR-0022 (workspace read access), ADR-0080 (agent runtime boundary)
- **Inherited from:** the v1 reference implementation (`../software-factory`)

## Context

M1 proved the boundary and M2 added the workflow engine, but no item had a code state: every run started from an empty
workspace. ADR-0021 requires **one code state per item and repository**, pinned once, that *all* agents of the item see.
ADR-0099 §3 gives v2 the shape: a per-item **session** materializes the workspace(s) at pinned commits. This records the
model delivered as M3.

## Decision

### 1. `Workspace` is a runtime CRD

`Workspace` (group `factory.ai-dlc.io`, namespaced, status subresource) is a runtime kind, **owned by its WorkItem, one
per linked repository**:

- `spec { workItemRef, repositoryRef, baseRef?, branch? }` — written by the WorkItem engine.
- `status { phase: Pending|Preparing|Ready|Failed, path, baseCommit, headCommit, message }` — written only by the
  `Workspace` controller (AGENTS.md rule 5).

`baseCommit` is **pinned once** and is the item's code state: every run of the item starts from it.

### 2. The `Workspace` controller prepares through a port

The `Workspace` controller depends on two small ports (rule 1, ISP):

- `RepositoryResolver` — resolves a `Repository` definition by name to its source (`local.path` or `git.url` +
  `defaultBranch`, plus `workspace.baseRef`/`setup`).
- `WorkspacePreparer` — materializes the pinned commit and returns `{ path, baseCommit, headCommit }`; and removes the
  files on deletion.

The controller is level-triggered and idempotent: re-reconciling a `Ready` workspace does nothing; a failure is visible
(`Failed`, `message`). Preparation runs **inside** the reconcile, synchronously, with the `Preparing` phase written
first so progress is visible; that is safe today (a single leader-elected worker per namespace). The in-flight guard
ADR-0021 describes — preparation off the reconcile path, fenced against concurrent workers — is **deferred** until
concurrent workspace workers exist (the same seam ADR-0021's addendum records), not added now.

### 3. The WorkItem engine waits for the code state

On entry, the engine creates one `Workspace` per `spec.repositoryRefs` (deterministic name, owned by the item) and
**does not create an `AgentRun` until every Workspace is `Ready`**. A `Failed` workspace fails the item with a visible
reason. Each `AgentRun` then carries the seed `repository@baseCommit` of the item's Workspaces — so **every agent of the
item sees the same pinned code state** (the M3 exit criterion).

### 4. The run's sandbox is given the pinned code state read-only

The factory (the `Workspace` controller) materializes the pinned code state; the data plane never sees the factory's
checkout at large. The control plane passes the run's provider a factory-materialized path per seed, and the session
**bind-mounts it read-only** at `/workspace/<repository>`; the runner works on the pinned commit. A run whose seed has
no materialized path runs with no code (the M1 behaviour), never with stale code. Materializing inside the runtime is
the deferred seam in §6.

### 5. Read-only code tools

`read_file`, `list_files` and `search_code` are added to the scoped tool surface (ADR-0080 §5), **workspace-bound** and
authorized by the run-scoped token (ADR-0022): paths must stay inside the workspace after resolving symlinks, `.git` is
never readable, and file reads are size-capped. The surface resolves the run's workspaces through a `WorkspaceLocator`
port.

**MVP seam.** ADR-0080's target is for workspace tools to run *runtime-local* (inside the sandbox), so the factory never
touches the candidate. M3 ships them **factory-side** against the factory-prepared, read-only workspace, which ADR-0022
explicitly allows; they move runtime-local with the runner's tool loop (the same temporary regression ADR-0080 §S4
records for OpenCode). No write/exec tool exists yet, so the factory and the run never see diverging content.

### 6. Deferred (seams, not decisions)

- Git preparation runs in the factory process for the `bwrap` backend; ADR-0080 §7 moves clone/fetch into the runtime.
- A missing checkout is **not** cloned from the network yet: a repository needs `local.path` (the `bwrap` backend has no
  egress). A path that exists but is not a git work tree is refused. **Superseded by ADR-0120 §2:** the preparer now
  clones `git.url` when there is no local path, using the `git.secretRef` token for a private remote.
- `Repository` definitions are resolved through the `RepositoryResolver` port; **a definition CRD** with a
  Kubernetes-backed resolver (superseded in part by `AGENTS.md` rule 22 — the file-backed resolver is not acceptable).
- `workspace.setup` is recorded but not executed (no sandboxed setup yet).

## Consequences

- An item's code state is a first-class, observable resource (`kubectl get workspaces`), owned and garbage-collected with
  the item.
- The engine cannot start a run before the code is pinned, so research and implementation are grounded in one commit.
- Read-only code tools make analysis agents useful without granting write or exec.
- The factory-side preparation and tools are explicit MVP seams; the architecture-reviewer should treat them as known
  temporary debt, not drift.

## Alternatives considered

- **Materialize inside the data plane from the start.** Deferred: the `bwrap` backend has no egress and no per-repo image,
  so a factory-owned checkout is the only way to pin a commit today (ADR-0021's preparer port is unchanged by the move).
- **Pin the commit on the `AgentRun`.** Rejected: the pin belongs to the item, not the run; two runs must not diverge.
- **A `Repository` CRD now.** Deferred: definitions are still file-backed in v2; the resolver port keeps the choice open.
- **Runtime-local read tools now.** Deferred to the runner's tool loop; the read-only factory-side tools are the M3 seam.
