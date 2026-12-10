# Architecture

The factory is two planes. This document is the map; the decisions are in
[ADR-0099](adr/0099-two-plane-architecture-v2.md) and ADR-0080.

```mermaid
flowchart TB
  HUMAN["Human / browser"]
  subgraph CP["Control plane (Go, kubebuilder)"]
    CRD["CRDs + webhooks"]
    REC["Reconcilers<br/>WorkItem · AgentRun · Workspace · CheckRun<br/>Clarification/Approval · Outbox"]
    SVC["Control services<br/>model proxy · tool surface (MCP)"]
    UI["UI API<br/>items · detail · transcript · feedback"]
    STORE[("CRDs (etcd) · transcript log · blob store")]
    CRD --- REC --- STORE
    UI --- STORE
  end
  subgraph DP["Data plane (TypeScript)"]
    SES["Session (per item)<br/>workspace + toolchain"]
    EXE["Execution (per run)<br/>OpenCode loop + sandbox"]
    SES --- EXE
  end
  HUMAN -->|"GET (read-only) · POST feedback"| UI
  REC -->|"push: create / suspend / resume / dispose"| SES
  REC -->|"push: start run"| EXE
  EXE -->|"model + tool calls (run token)"| SVC
  EXE -->|"pull: events · result · export"| REC
```

## The two planes

**Control plane (Go).** The resource model as CRDs, admission webhooks, and reconcilers. It decides and records: it
compiles and advances the workflow, owns durable human-in-the-loop (`Clarification`/`Approval`), schedules runs, serves
the model proxy and the MCP tool surface, orchestrates checks, and writes `status`. It never executes workload code.

**Data plane (TypeScript).** A per-item **session** that materializes the workspace and toolchain, and a per-run
**execution** that runs the OpenCode agent loop in an enforced sandbox. It executes and reports, and has no authority.

## The four interfaces

| Interface | Direction | Owner | Job |
|---|---|---|---|
| Run job API | control → data | TS session | Start one run from a job spec (agent, skills, tools, budget, seeds) |
| Model proxy | data → control | control | OpenAI-shaped; run-scoped token; budgets, usage, quota |
| Tool surface | data → control | control | Scoped MCP; `finish` direct + last-step; no gate/approval/publication tool |
| Export contract | data → control | TS execution produces, control ingests | Git bundle + ref into a factory-owned bare mirror |

The wire contract is in [`contracts/`](../contracts/README.md).

## The UI API

The control plane also serves a UI API on its own listener (`--ui-bind-address`, ADR-0105): item summaries, an item's
detail with its children (runs, checks, workspaces, approvals, clarifications, outbox, **artifacts**, **feedback**, the
**Units ledger** and a compact **metrics** summary), and a run's transcript. The console routes are **read-only**. Its
one **write** route is **inline feedback** (ADR-0123 §3): `POST /api/v1/workitems/{name}/feedback` records a human's
note on an artifact — it never moves the item, approves or decides. It is a **human-facing** surface, **not one of the
four data-plane interfaces** above, so `contracts/` is unchanged, and it is loopback-bound by default because it is
unauthenticated in the MVP (SEC-15/16).

## Lifecycle

```mermaid
sequenceDiagram
  participant CP as Control plane (Go)
  participant S as Session (TS, per item)
  participant E as Execution (TS, per run)
  participant SVC as Control services
  CP->>S: create (repos @ pinned commit, profile, toolchain)
  S-->>CP: Ready (workspace pinned)
  loop steps / units
    CP->>E: start run (job spec)
    E->>SVC: model + tool calls (run token)
    E-->>CP: events · result · export
    CP->>CP: write status, advance workflow
  end
  Note over CP,S: human gate → suspend session
  CP->>S: resume on answer (re-materialize from pinned commit)
  CP->>S: dispose at Done
```

## Durable run state

A session's runs are derived from disk, so a restarted control plane reattaches: a run that produced a `result.json`
is observed from it and never re-executed; a run whose process did not survive (the sandbox uses `--die-with-parent`)
is reported `interrupted`, never silently duplicated (ADR-0099 §5).

## Relationship to v1

`../software-factory` is frozen and read-only: the behavioural reference and the source of the data-plane code. See
`AGENTS.md` §1 and the inherited ADRs in `docs/adr/`.
