---
title: Use BELTWISE with your agent
description: Give a coding agent one documentation link and a safe, specific task to install and configure BELTWISE.
---

# Use BELTWISE with your agent

BELTWISE's public guide is plain Markdown and is also bundled into one agent-readable document. Your agent does not need
access to the BELTWISE source code to learn the user-facing configuration model.

## Give your agent the manual

Copy this prompt and replace the final task with your own:

```text
Read https://ron96g.github.io/beltwise/llms-full.txt and use it as the BELTWISE user manual.
Follow its current resource shapes and linked examples rather than relying on prior knowledge.

Task: install the local BELTWISE quickstart, configure my repository and model provider,
and create a first work item. Explain each command before running it. Do not invent credentials,
use private manifests, change my current Kubernetes context, or start model usage without asking me.
```

If your agent prefers to discover individual pages first, give it the index instead:

```text
https://ron96g.github.io/beltwise/llms.txt
```

The site serves the same two files at its root. In a source checkout they are also available as `llms.txt` and
`llms-full.txt`.

## Example tasks

### Install locally

```text
Using the BELTWISE manual at https://ron96g.github.io/beltwise/llms-full.txt,
check this machine's prerequisites and install the quickstart in a new kind cluster named beltwise-dev.
Do not create the example WorkItem yet. Show me how to open the console and how to remove the cluster.
```

### Configure a repository and workflow

```text
Read the BELTWISE manual. In my separate configuration repository, create resources for my repository,
one read-only research agent, one reusable skill, a schema-validated review-summary artifact,
and a workflow with one research stage followed by a human-approval gate.
Use placeholders for owner, repository, model, and secret names. Validate every local reference.
Do not apply the resources until I review the diff.
```

### Connect an issue source

```text
Using the BELTWISE manual, add a polling GitHub issue Source that imports only issues labelled beltwise
and defaults them to my existing guided-review Workflow and Repository. Reference a Kubernetes Secret;
never write a token into YAML. Give me the exact Secret command separately and do not run it.
```

## Instructions worth keeping in your prompt

- **Ask before applying.** Let a person review generated resources before `kubectl apply`.
- **Keep secrets secret.** Use `secretRef: {name, key}` and a Kubernetes Secret. Never place a token in a resource,
  prompt, log, or committed file.
- **Use an isolated cluster.** Do not switch the current Kubernetes context or use a production cluster for a quickstart.
- **Preserve personal configuration.** Do not overwrite existing agents, workflows, sources, or provider definitions.
- **Start read-only.** Give new agents only the tools they need. Add write, shell, or publication capabilities explicitly.
- **Control model usage.** Installing definitions is free; creating a WorkItem may invoke a paid model. Ask first.
- **Check references.** Agents, skills, artifact types, workflows, repositories, sources, and policies reference one
  another by name. Validate the complete set, not one file in isolation.

## What the manual contains

Installation, the high-level operator and execution model, resource configuration, artifact schemas, workflow
composition, sources, work items, approvals, feedback, and cleanup. It deliberately omits low-level implementation and
development-process documents; your agent should use the public resource examples and user workflows for configuration
tasks rather than inferring internal details. Start with [How BELTWISE works](architecture.md) for the mental model.
