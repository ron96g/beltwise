# Roadmap

Where the software factory is and where it goes next. The **binding** milestone table — scope, exit criteria and
status per item — is [`AGENTS.md` §4](AGENTS.md#4-plan-mvp-first-then-increments); every item is backed by an
[ADR](docs/adr/README.md) and proven by acceptance criteria ([`acceptance/criteria.yaml`](acceptance/criteria.yaml)).
This page is the overview: the themes, the order and why.

## The loop we are closing

The factory covers the delivery loop end to end, one workflow per step; a human decides at every gate.

```mermaid
flowchart LR
  I[intent<br/>issue · manual · alert] --> P[factory-plan<br/>plan · design · implement · verify]
  P --> PR[pull request<br/>+ feedback rounds]
  R[pr-review<br/>colleagues' PRs] --> PR
  PR -->|merged · release cut| RR[release-rollout<br/>config MR on GitLab]
  RR --> O[observe<br/>bake window]
  O -->|alert| T[incident-triage<br/>read-only]
  T -->|follow-up| I
```

| Step | Workflow | Status |
|---|---|---|
| Plan, design, implement, verify, ship a PR | `factory-plan` | ✅ |
| Address review feedback on the factory's PR until merged | `factory-plan` (M37) | ✅ |
| Review a colleague's PR with its discussion and CI | `pr-review` (C20, C23) | ✅ |
| Prepare the deployment change for a release | `release-rollout` (R1) | planned |
| Watch a rollout and triage what breaks | `incident-triage` + observe (O1, O2) | planned |

## Done

- **v2.0–v2.9** — the two-plane walking skeleton, workflows and gates, workspaces, checks, outbox and sources, the
  console, Rivet, artifacts and Units, the real `factory-plan`, all v1 workflows ported (M1–M36, C1–C19).
- **Recent** —
  - reviews see the PR's discussion and CI (C20);
  - a typed, readable verification report (C21);
  - every published Mermaid diagram parses (C22);
  - the result stays visible, and a review on your own PR still posts (C23);
  - the factory's PR has a real description (C24);
  - the factory addresses review feedback on its own PR: one PR per item, triaged rounds, one reply per point,
    commenting reviews count, a settle window (M37).

## Next

The planned items, in the order their dependencies allow. Items in the same column can run in parallel.

```mermaid
flowchart LR
  F1[F1 · neutral forge seams] --> F2[F2 · GitLab support]
  F1 --> B1[B1 · item base:<br/>PR / branch / commit]
  F2 --> R1[R1 · release rollout]
  R1 --> O2[O2 · observe the rollout]
  O1[O1 · alert-driven incident triage<br/>+ ToolServer · Grafana MCP] --> O2
  X1[X1 · factory as MCP server]
  P1[P1 · fan-out specialists + judge]
  F1 --> P2[P2 · review follow-up rounds]
```

| # | Theme | What you get | ADR | Depends on |
|---|---|---|---|---|
| **F1** | Forges | GitHub and GitLab behind one vocabulary; registries keyed by host type | [0163](docs/adr/0163-forge-neutrality-github-and-gitlab.md) | — |
| **F2** | Forges | GitLab issues, merge requests, reviews, pipelines; GitLab repositories | [0163](docs/adr/0163-forge-neutrality-github-and-gitlab.md) | F1 |
| **B1** | Planning | Start an item from a PR, branch or commit; the PR's discussion as context; a stacked PR | [0168](docs/adr/0168-work-item-base-pull-request-branch-commit.md) | F1 |
| **P1** | Review | Parallel specialist reviewers (security, correctness, design, API) merged by a judge | [0170](docs/adr/0170-fan-out-steps-parallel-specialists-and-judge.md) | — |
| **P2** | Review | `pr-review` follows up on the author's replies and new commits: 👍 / one follow-up / 👀 hand-over per thread, new findings only on new code | [0172](docs/adr/0172-pr-review-follow-up-rounds.md) | F1 |
| **X1** | Integration | Your local agent reads any item's workflow and artifacts and asks the factory's agents, over MCP | [0169](docs/adr/0169-factory-mcp-server-read-and-ask.md) | — |
| **R1** | Delivery | A published release opens a human-reviewed config MR on the GitLab config repo (`DeploymentTarget`) | [0167](docs/adr/0167-release-rollout-config-repository.md) | F2 |
| **O1** | Operations | Pushed alerts start a read-only incident triage with telemetry via Grafana MCP; follow-ups become items | [0171](docs/adr/0171-operations-triage-alerts-start-an-investigation.md) | — |
| **K1** | Platform | Runs and checks as hardened pods across the cluster; the runtime surface over TCP with enforced egress | [0187](docs/adr/0187-kubernetes-data-plane-backend.md) | — |
| **O2** | Operations | A release item watches its rollout for a bake window and triages alerts on the release | [0171](docs/adr/0171-operations-triage-alerts-start-an-investigation.md) | R1, O1 |

Suggested order: **F1** first (it unblocks four items), then **F2 ∥ B1 ∥ P1 ∥ P2**, then **R1 ∥ O1**, then **O2**;
**X1** fits anywhere.

## Candidates (not yet decided)

Raised while running the factory; each needs a decision (ADR) before it becomes an item.

- **Self-healing workspaces** — a Workspace whose files are gone is re-prepared instead of failing every run until a
  human deletes it.
- **Verify runs every mapped check** — the verify stage runs all checks the validation plan maps to criteria at the
  final candidate, so no criterion stays "awaiting evidence" only because a Unit ran it on an earlier commit; and a
  console action to run a declared check on the current candidate.
- **Fan-out follow-ups** — a code pre-merge before the judge, and a per-branch `required` flag (ADR-0170's accepted
  risks).
- **Promotion and rollback** — release rollout beyond the first environment; rollback as a human-approved workflow.

## Later themes

From AGENTS.md §4: recovery, knowledge (`KnowledgeSource`), issue proposals, notifications, metrics, **auth** (which
also opens the MCP server and the console beyond loopback), and multi-tenant namespaces.
