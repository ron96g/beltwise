---
title: How BELTWISE works
description: A high-level guide to BELTWISE as a Kubernetes-native operator, its control and data planes, OpenCode harness, everything-as-code model, and data-plane safeguards.
---

# How BELTWISE works

BELTWISE has two clear responsibilities: a **control plane** that decides and records, and a **data plane** that executes
and reports. A strict boundary keeps agents productive without giving them control over approvals, credentials, or
publication.

```mermaid
flowchart LR
  Input["Git-defined resources<br/>Human intent + approvals"] --> CP
  CP["CONTROL PLANE<br/>Kubernetes operator<br/>Workflow · gates · evidence · outbox"]
  DP["DATA PLANE<br/>OpenCode agent<br/>Workspace + enforced sandbox"]
  CP -->|"Run job + scoped token"| DP
  DP -->|"Model + MCP calls"| CP
  DP -->|"Events + git export"| CP
  CP -->|"Approved publication"| Output["GitHub / GitLab"]

  classDef external fill:#f8fafc,stroke:#64748b,color:#0f172a,stroke-width:1.5px;
  classDef control fill:#0f766e,stroke:#115e59,color:#ffffff,stroke-width:2px;
  classDef data fill:#155e75,stroke:#164e63,color:#ecfeff,stroke-width:2px;
  class Input,Output external;
  class CP control;
  class DP data;
  linkStyle default stroke:#475569,stroke-width:1.5px;
```

## Kubernetes-native operator

BELTWISE runs as a **Kubernetes-native operator**. Its definitions and runtime objects are custom resources with the
familiar `apiVersion`, `kind`, `metadata`, `spec`, and `status` shape.

You declare the desired state in `spec`: which workflow to use, which repositories an item may touch, which model tiers
agents request, and where a human gate belongs. Controllers reconcile that desired state into workspaces, agent runs,
checks, artifacts, approvals, and outbound messages. Only controllers write `status`.

This gives users familiar operational tools:

- inspect resources with `kubectl get` and `kubectl describe`;
- keep configuration in a Git repository and apply it with Kustomize or a GitOps controller;
- use Kubernetes namespaces for resource scope and Secret references;
- recover from a controller restart without losing durable work, approvals, or transcripts.

The control plane does not execute repository code itself. It schedules and evaluates work through explicit contracts.

## Everything as code

**Everything as code** means the factory is configured and steered through declarative resources rather than mutable
console-only state:

- **Definitions as code:** Agents, Skills, ArtifactTypes, Workflows, Repositories, Sources, ModelProviders,
  SandboxProfiles, and ApprovalPolicies are authored in Git and applied as resources.
- **Work as code:** a WorkItem declares intent, workflow, repositories, and revision. Its inputs and outputs are typed
  artifacts rather than hidden prompt state.
- **Changes as code:** implementation runs work in a git checkout and export a candidate commit. Reviews, checks, and
  publication refer to that candidate.
- **Decisions as records:** approvals, clarifications, feedback, checks, and publications remain inspectable resources.

Your own definitions can stay in a private configuration repository. BELTWISE resolves the applied resources from the
Kubernetes API; it does not read that repository or definition files from disk at runtime.

## Control plane: decide and record

The control plane is the authority. It:

- compiles and advances Workflows;
- creates durable WorkItems, AgentRuns, CheckRuns, Artifacts, Approvals, and Clarifications;
- evaluates gates and check evidence;
- issues run-scoped credentials and proxies model requests;
- records the factory's own **observed** model and tool activity;
- publishes approved effects through an idempotent outbox.

An agent cannot mark its own output approved, decide a gate, or publish directly. The console's human-facing actions are
also separate from the runtime-facing surface available to a run.

## Data plane: execute and report

The data plane prepares a per-item workspace and runs each agent invocation in an enforced sandbox. It has no workflow
or publication authority. Its events and exports are treated as **reported**, untrusted input that the control plane
checks against its own records.

The two planes meet through four small contracts:

1. a **run job API** describing the agent, inputs, outputs, workspace, and limits;
2. a **model proxy** that keeps provider credentials in the control plane;
3. a scoped **MCP tool surface** for authorized factory operations such as artifact publication;
4. an **export contract** that returns the run's git diff for control-plane ingestion.

This separation lets the data plane change execution backends without changing the meaning of a Workflow or its gates.

## OpenCode as the agent harness

BELTWISE uses **OpenCode** to host agent sessions rather than maintaining a bespoke prompt-and-tool loop.

For each run, BELTWISE delivers the selected Agent and Skills as native OpenCode configuration. OpenCode then provides:

- the agent session and model/tool loop;
- native file and search tools plus explicitly permitted write or shell tools;
- progressive skill disclosure, so instructions load when needed instead of filling every prompt;
- isolated subagent sessions for focused exploration whose report returns to the parent;
- its Code Mode capabilities where available.

Model calls still go through BELTWISE's proxy and factory tools through the scoped MCP surface. OpenCode runs the agent;
it does not receive control-plane authority.

## Data-plane security measures

Security comes from several independent boundaries:

| Measure | What it prevents |
|---|---|
| **Enforced sandboxes** | Repository code and shell commands run only inside an enforced sandbox, never unsandboxed on the operator's host. |
| **gVisor by default on Kubernetes** | Workloads use a user-space kernel; an unavailable requested isolation class is refused, not silently downgraded. |
| **Restricted runner pods (Kubernetes backend)** | Runs have no ServiceAccount token and use narrowly scoped runtime access. |
| **NetworkPolicy and a startup canary (Kubernetes backend)** | Egress is limited to the runtime listener; the canary proves external network and DNS access fail before agent code starts. |
| **Process and network isolation (`bwrap` backend)** | Local runs use bubblewrap's process/filesystem isolation; a profile's network `none` mode uses an unshared network namespace. |
| **Run-scoped tokens** | A run receives short-lived, audience-limited access instead of a provider key or long-lived secret. |
| **Secret references only** | Resources carry `{name, key}` selectors; values stay in Kubernetes Secrets and out of prompts, logs, and exports. |
| **Scoped MCP tools** | Agents can perform only declared factory operations, never gate decisions or arbitrary control-plane calls. |
| **Profile-controlled filesystem and resources** | Images, read-only roots, temporary directories, CPU, memory, process counts, and time budgets constrain execution. |
| **Observed versus reported records** | A runtime cannot erase or rewrite what the proxy and tool surface independently observed. |
| **Untrusted export ingestion** | Returned git data is inspected as untrusted input; workload hooks and configuration never become factory instructions. |
| **Human-approved outbox effects** | External publication follows the approved Workflow path and is retried idempotently. |

Use a read-only Agent on a SandboxProfile with network `none` as your starting point. Add write tools, shell access,
network access, and publication only when the task justifies them.

## What this means when you configure BELTWISE

You define **what the control plane should reconcile** in Kubernetes resources. The data plane then uses OpenCode to do
the concrete work inside those limits. Artifacts and exports return as evidence; gates and humans decide what happens
next.

Continue with [Building blocks](building-blocks.md) to configure the resources, or
[Create a workflow](workflows.md) to define the journey they follow.
