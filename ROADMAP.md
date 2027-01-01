# Roadmap

Where BELTWISE is and where it goes next. The **binding** milestone table — scope, exit criteria and status per
item — is [`AGENTS.md` §4](AGENTS.md#4-plan-mvp-first-then-increments); every item is backed by an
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
| Review a colleague's PR with its discussion and CI | `pr-review` (P1, P2, C20, C23) | ✅ |
| Prepare the deployment change for a release | `release-rollout` (R1) | planned |
| Watch a rollout and triage what breaks | `incident-triage` + observe (O1, O2) | planned |

## Done

- **v2.0–v2.9** — the two-plane walking skeleton, workflows and gates, workspaces, checks, outbox and sources, the
  console, Rivet, artifacts and Units, the real `factory-plan`, all v1 workflows ported (M1–M36, C1–C19).
- **Second-generation console and workflows** — typed and readable artifacts, the phase-centric item detail, the
  board, the discussion session, workspaces and safe recovery seams, outbound review rounds:
  - reviews see the PR's discussion and CI, post inline and stay visible; Mermaid diagrams are validated and laid out
    correctly (C20–C23, C35–C36, M44);
  - the factory's PR has a real description; feedback rounds, allowed bots, automatic re-review at a moved head,
    re-review at latest fetching the source head first, and one PR per item (C24–C25, M37, C31, C37);
  - the console reads at a glance: tabs, newest attempt only, each artifact and failure once, collapsible cards, live
    activity and a live check log (M39, M41, M44, C33);
  - the console acts for humans: New item, Sync, Restart (stage or step), gate decisions, clarifications, plan
    decisions, inline feedback, Refresh and Re-review at latest, Export (M22–M25, M27–M30, M38);
  - Rivet answers about resources and acts only on confirm; explanations, inline discussion and A2UI-ready rendering
    seams (M31, M33–M35, M40);
  - the login page: a three.js orbital-sunrise intro and sign-in stub (M42), now a real OIDC sign-in (M45);
  - team collaboration: OIDC sign-in and `SubjectAccessReview`-scoped routes (T1), one accountable owner per item,
    enforced role-based gate approvers, IdP groups mapped to internal roles through `RoleMapping` CRs (ADR-0223), and
    namespace-wide collaborators (M45; peer feedback threads removed by ADR-0221).
- **Factory correctness** — review findings inline, approved decisions kept, readiness checks that build and run only
  affected modules, retries with feedback, evidence and context inputs, the pull request loop, egress allowlist,
  shared caches, pod reaping, recovery classification and smallest-unit retries with a stall check, an item recovery
  budget and a pinned data plane, and re-review at latest fetching the head first (C9–C40).
- **Platform and definitions** — every kind is a CRD resolved from the API server; definitions live in the manifests
  repository with a generic public quickstart; the Kubernetes data plane (hardened pods, gVisor, egress proxy, shared
  caches, toolchain images); the production images and one-command install (C1–C3, K1–K5, OSS1, ADR-0215–0219).
- **Forges** — neutral forge vocabulary, GitHub and GitLab connectors, GitLab repositories and merge requests,
  approval policies for low-impact gates (F1, F2, A1).
- **Models and review** — different model families for review and verification, reachable-model catalog, Responses
  API, fan-out on every family, parallel specialist reviewers joined by a judge, PR review follow-up rounds
  (MM1–MM4, P1, P2).
- **Operations** — retrospectives that act, with registered metrics and version comparison (RT1).
- **Collaboration** — OIDC sign-in and scoped RBAC (T1), one accountable owner per item, enforced role-based gate
  approvers, IdP-group-to-internal-role mapping via `RoleMapping` CRs, and namespace-wide collaborators (M45,
  ADR-0220, amended by ADR-0221 and ADR-0223).

## Next

The remaining items from `AGENTS.md` §4, grouped by theme. Status in parentheses reflects the binding table and the
ADR.

```mermaid
flowchart LR
  O1[O1 · incident triage<br/>+ ToolServer · Grafana MCP]
  R1[R1 · release rollout] --> O2[O2 · observe the rollout]
  O1 --> O2
  A2[A2 · planning gates approved<br/>by independent assessment]
  M32[M32 · Rivet answers with<br/>console components · A2UI]
  P3[P3 · follow-up approvals]
  B1[B1 · item base:<br/>PR / branch / commit]
  G1[G1 · line-level attribution]
  X1[X1 · factory as MCP server]
  T2[T2–T5 · tenant namespaces,<br/>data isolation, quotas, console]
```

| # | Theme | What you get | ADR | Depends on | Status |
|---|---|---|---|---|---|
| **O1** | Operations | Alert webhook starts a read-only incident triage with a `ToolServer` CRD (Grafana MCP); follow-ups become items; completes **C3** | [0171](docs/adr/0171-operations-triage-alerts-start-an-investigation.md) | — | ☐ |
| **R1** | Delivery | A published release opens a human-reviewed config MR on the GitLab config repo (`DeploymentTarget`) | [0167](docs/adr/0167-release-rollout-config-repository.md) | — (F2 done) | ☐ |
| **O2** | Operations | A release item watches its rollout for a bake window and triages alerts on the release | [0171](docs/adr/0171-operations-triage-alerts-start-an-investigation.md) | R1, O1 | ☐ |
| **A2** | Governance | Planning gates approved by an independent impact assessment, with signals, dry-run and audit sampling | [0182](docs/adr/0182-agent-assessed-approval-for-planning-gates.md) | — (MM1 done) | ☐ (ADR Proposed) |
| **M32** | Console | Rivet replies with real console components inline (A2UI v1.0), a surface action goes through the same confirmed path | [0143](docs/adr/0143-rivet-answers-with-a2ui.md) | — | ☐ (ADR Proposed) |
| **P3** | Reviews | A follow-up round posts an approval when the factory's verdict improves | [0185](docs/adr/0185-follow-up-round-approves-an-improved-verdict.md) | — | ☐ (ADR Proposed) |
| **B1** | Planning | Start an item from a PR, branch or commit; the base's context as input; a stacked PR | [0168](docs/adr/0168-work-item-base-pull-request-branch-commit.md) | — (F1 done) | ☐ |
| **G1** | Attribution | Line-level attribution of factory code with Git AI notes per run; blame view and PR body counts | [0193](docs/adr/0193-agent-blame.md) | — | ☐ (ADR Proposed) |
| **X1** | Integration | A local agent reads any item's artifacts and asks the factory's agents over MCP; no write tools | [0169](docs/adr/0169-factory-mcp-server-read-and-ask.md) | — | ☐ |
| **T2–T5** | Multi-tenancy | A namespace per tenant, data-plane isolation, quotas, tenant-aware console (T1 is delivered in M45) | [0197](docs/adr/0197-multi-tenancy.md) | — (T1 done) | ☐ (ADR Proposed) |

Priority order (agreed): **1. O1**, **2. R1**, **3. O2** (needs R1 + O1), then **A2**, **M32**, **P3**, **B1**, **G1**, **X1**, and **T2–T5** later.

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
- **Replay benchmark** — RT2, the retrospective replay benchmark deferred from ADR-0196.

## Later themes

From AGENTS.md §4: knowledge (`KnowledgeSource`), issue proposals, notifications, metrics, and multi-tenant
namespaces. `ToolServer` is completed by O1; `KnowledgeSource` stays deferred until it has a consumer.
