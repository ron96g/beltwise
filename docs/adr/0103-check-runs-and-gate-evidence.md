# ADR-0103: Check runs and gate evidence

- **Status:** Accepted
- **Date:** 2026-11-28
- **Extends:** ADR-0099 (two-plane architecture), ADR-0101 (workflow engine and gates), ADR-0027 (gate evidence), ADR-0061 (verification tiers and side-effect-free checks), ADR-0080 (agent runtime boundary)
- **Inherited from:** the v1 reference implementation (`../software-factory`)

## Context

M2's gates route an item on the outcome a run *reported*; nothing verifies the candidate with the repository's own
commands. ADR-0027 makes the verify gate the **automated checks**, and ADR-0080 §8 fixes where they run: checks run in a
**factory-controlled runtime, from the exported commit** — never in the agent's workspace and never on the host. This
records the model delivered as M4.

## Decision

### 1. `CheckRun` is a runtime CRD

`CheckRun` (group `factory.ai-dlc.io`, namespaced, status subresource) is a runtime kind, **owned by its WorkItem**:

- `spec { workItemRef, repositoryRef, check, commit, timeoutSeconds? }` — written by the WorkItem engine. `commit` is the
  candidate commit (the agent run's ingested `exportRef`); `check` names a `Repository.spec.checks` entry.
- `status { phase: Pending|Running|Succeeded|Failed, result: pass|fail, evidence, message, conditions }` — written only
  by the `CheckRun` controller (rule 5).

### 2. The `CheckRun` controller executes from the exported commit through a port

The `CheckRun` controller depends on two ports (rule 1):

- `Resolver` (the `Repository` definition port) — resolves `check` to its `command` and timeout.
- `CheckExecutor` — runs one command against the candidate commit and returns `{ passed, exitCode, log }`.

The executor materializes the commit into a **throwaway checkout of the factory-owned bare mirror** (never the agent's
workspace, never the source checkout) and runs the command inside the enforced sandbox with **no network** (rule 18,
ADR-0080 §7). The result and the captured output are the **evidence**.

### 3. A `check` gate runs the checks and routes on the evidence

`GateSpec.Type` gains **`check`** (alongside `automated`, `decision`, `human-approval`). At a `check` stage the engine:

- reads the item's **candidate commit** (`WorkItem.status.candidateCommit`, recorded from the agent run's `exportRef`);
- creates a `CheckRun` with a deterministic name (`<item>-<stage>-r<round>`, idempotent — rule 6) and waits;
- routes **pass** to `routes[pass]` (else the next declared stage, like `automated`) and **fail** to `routes[fail]`
  (else fails the item with the check's message — a failed check never silently ends the item as done).

Re-reconciling creates no duplicate `CheckRun`.

### 4. Evidence is recorded and shown

`CheckRun.status.evidence` holds the result, exit code and a clipped log. The item records the check it ran and its
result (`WorkItem.status.lastCheck`), so the gate — and later the UI — shows the evidence behind the routing decision.

### 5. Deferred (seams, not decisions)

ADR-0061's tiers, scopes and declared caches; ADR-0027's full evidence derivation (verdicts, staleness, guarded
approvals); checkpoint/restore of a mutated candidate; `waivableChecks`; isolated candidate copies; and
baseline/preflight runs are **deferred**. M4 runs one named check per stage, from the exported commit, and records it.

## Consequences

- The verify gate is real: an item cannot advance past a `check` stage on unreported claims, only on executed evidence.
- Checks are observable resources (`kubectl get checkruns`), owned and garbage-collected with the item.
- The candidate commit is a first-class item field, so a check binds to the exact code it verified.
- `Repository.spec.checks` gains a second consumer; the definition port moves to `internal/repository` (rule 20).

## Alternatives considered

- **Route on the agent's self-reported outcome only.** Rejected: ADR-0027 already makes the verify gate the checks.
- **Run checks in the agent's workspace.** Rejected: the workspace is agent-writable and not the reviewed commit
  (ADR-0061 §2); checks bind to the exported commit.
- **Run checks on the host.** Rejected: rule 18 — no free-form execution outside a sandbox.
- **A `CheckRun` per check in a list, with tiers now.** Deferred: M4 proves the lifecycle with one named check.
