---
title: BELTWISE documentation
description: Install BELTWISE, configure your factory, compose workflows, and turn an intent into reviewed work.
---

# BELTWISE documentation

**The Factory Must Grow.** BELTWISE turns work from your issue tracker, change requests, or a manual request into
agent-produced artifacts, code, checks, and reviewed publications. You choose the building blocks; agents do the work;
people make the important decisions.

## Choose your path

| I want to… | Start here |
|---|---|
| Install BELTWISE locally | [Getting started](getting-started.md) |
| Ask my agent to install and configure it for me | [Use BELTWISE with your agent](agent-guide.md) |
| Understand the vocabulary | [Concepts](concepts.md) |
| See how the operator, OpenCode, and sandboxes fit together | [How BELTWISE works](architecture.md) |
| Connect repositories, models, and sources | [Building blocks](building-blocks.md) |
| Define the outputs agents produce | [Artifacts](artifacts.md) |
| Compose a workflow | [Workflows](workflows.md) and [Workflow reference](stage-blocks.md) |
| Create and steer work | [Daily use](user-journey.md) |

## The shortest path

1. Fetch and run `./install.sh` on a Linux machine with Docker and the other prerequisites — no git clone required.
2. Configure a model provider secret.
3. Apply `examples/quickstart/workitem.yaml`.
4. Open the console, read the resulting `project-brief`, and approve or reject the gate.
5. Replace the generic repository, agent, and workflow with your own.

## Documentation for agents

Give your agent this link and a task:

```text
https://ron96g.github.io/beltwise/llms-full.txt
```

It contains the complete public user guide in one plain-text document. The smaller
[`llms.txt`](https://ron96g.github.io/beltwise/llms.txt) is the discovery index. See
[Use BELTWISE with your agent](agent-guide.md) for copyable prompts and safe operating instructions.

The public guide intentionally covers **using and configuring BELTWISE**, not its internal design or development
process. To contribute code, see [CONTRIBUTING.md](https://github.com/ron96g/beltwise/blob/main/CONTRIBUTING.md).
