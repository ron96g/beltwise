---
title: Concepts
description: The small set of user-facing ideas behind BELTWISE work items, definitions, artifacts, workflows, and approvals.
---

# Concepts

BELTWISE separates **what you want done** from **how your factory is configured**.

## Definitions and work items

A **definition** is a reusable resource you configure: an Agent, Skill, Workflow, ArtifactType, Repository, Source,
ModelProvider, SandboxProfile, or ApprovalPolicy. You apply definitions to Kubernetes and BELTWISE reads them there.
Keep your own definitions in Git; they can stay private.

A **WorkItem** is one request moving through a Workflow. Its title, description, context, source, workflow, repositories,
and optional revision tell agents what to do and where to do it.

A WorkItem moves through phases such as `Running`, `AwaitingApproval`, `Blocked`, and `Done`. The console shows the
current stage, produced artifacts, checks, and anything that needs you.

## The entry artifact: signal

Every WorkItem gets a `signal` artifact from its intent. The first step normally declares `signal` as an input. Later
steps receive other artifact types, so context moves through explicit, inspectable outputs rather than an ever-growing
shared prompt.

## Agents and skills

An **Agent** is a role with a prompt, model tier, allowed skills, and a ceiling on tools. Use a narrow prompt and the
smallest practical tool set.

A **Skill** is a reusable procedure an Agent may load. Skills are discovered by name and description and loaded when
needed. Put the stable procedure in a Skill and the role-specific responsibility in the Agent.

## Artifacts

An **ArtifactType** defines an output's format and optional content contract. A step declares which types it reads and
which it must publish. An **Artifact** is one immutable result of a run; a revision creates a new version instead of
rewriting history.

Artifacts can hold plans, designs, research notes, review reports, validation plans, or any other output your workflow
needs. See [Artifacts](artifacts.md).

## Workflows, stages, and steps

A **Workflow** contains ordered **phases**. A phase contains **stages**, and a stage contains ordered **steps**. Each
ordinary step invokes one Agent. A stage may also contain a gate, a bounded loop, or publication effects.

Use phases for the user's high-level journey, stages for meaningful checkpoints, and steps for distinct agent tasks.

## Gates and clarifications

A **gate** decides how work continues. It can route on a reported outcome, run checks, or wait for a human approval.
A rejected human gate can return to the stage that produced the work; the rejection reason reaches the next attempt.

A **clarification** records a question an agent cannot answer itself. Answering it resumes the work with the answer as
input. Neither one is silently bypassed by an agent.

## Repositories and sources

A **Repository** identifies the code an item works on, its base revision, sandbox, setup commands, and optional checks.
A **Source** identifies where work comes from and which workflow and repositories imported items inherit. `manual` is
for items you create yourself; GitHub and GitLab connectors import issues and change requests.

## Models and sandboxes

Agents request a **model tier** such as `reasoning`, `coding`, or `fast`. A **ModelProvider** maps tiers to concrete
models and references its credential by Secret name and key.

A **SandboxProfile** declares the execution image, resource bounds, network mode, isolation class, caches, and tools for
work that needs a sandbox. Start with network `none` and a read-only agent; expand only when the task requires it.

## Next steps

- See the operator, control/data-plane boundary, OpenCode, and safeguards in [How BELTWISE works](architecture.md).
- Configure the resources in [Building blocks](building-blocks.md).
- Learn output contracts in [Artifacts](artifacts.md).
- Put them together in [Workflows](workflows.md).
