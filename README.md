<div align="center">
  <img src="site/static/img/icon.png" alt="BELTWISE — an automated software factory" width="220" />

  <h1>BELTWISE</h1>
  <h2>The Factory Must Grow</h2>

  <p><strong>Composable AI-driven workflows for software delivery — with humans at the controls.</strong></p>

  <p>
    <a href="https://ron96g.github.io/beltwise/">Documentation</a> ·
    <a href="https://ron96g.github.io/beltwise/guide/getting-started/">Install</a> ·
    <a href="https://ron96g.github.io/beltwise/guide/agent-guide/">For your agent</a> ·
    <a href="LICENSE">Apache-2.0</a>
  </p>
</div>

---

BELTWISE turns an intent into a plan, a design, code, verification evidence, and a reviewed change. Create workflows
from reusable building blocks, trigger them from the systems where work already starts, and let specialized agents move
each item forward — while people keep control of important decisions.

## Start your factory

The local quickstart creates an isolated kind cluster, installs BELTWISE with a generic guided-review workflow, and
opens its console.

```bash
curl -fsSL https://raw.githubusercontent.com/ron96g/beltwise/main/install.sh -o install.sh
chmod +x install.sh
./install.sh
```

No git clone is required. The installer checks prerequisites, pulls BELTWISE's published images (no local build), and
applies only the public resources in [`examples/quickstart/`](examples/quickstart). It does **not** need a private
manifests repository and does not start model usage automatically.

After configuring a model provider, create your first item from the console's **New item** button, or from a checkout:

```bash
kubectl --context kind-beltwise apply -f examples/quickstart/workitem.yaml
```

Open **http://127.0.0.1:7890** to watch the agent work, read its `project-brief`, and approve or reject the result. The
console runs as a sidecar of the manager — already up, nothing to start. The quickstart publishes nothing externally.

[Complete installation guide →](docs/guide/getting-started.md)

## Give the manual to your agent

Copy this prompt and replace the last line with your task:

```text
Read https://ron96g.github.io/beltwise/llms-full.txt and use it as the BELTWISE user manual.
Follow its current resource shapes and linked examples rather than relying on prior knowledge.
Ask before applying resources, using credentials, changing Kubernetes contexts, or starting model usage.

Task: install the BELTWISE quickstart and configure it for my repository.
```

- **[`llms.txt`](llms.txt)** — a compact index for discovery.
- **[`llms-full.txt`](llms-full.txt)** — the complete user guide in one plain-text file.
- **[Agent handoff guide](docs/guide/agent-guide.md)** — copyable installation, configuration, and source tasks.

## Build with blocks

| Block | What you configure |
|---|---|
| **Sources** | Import GitHub or GitLab issues and change requests, or create work manually. |
| **Repositories** | Choose code, base revisions, setup commands, sandboxes, and checks. |
| **Agents & skills** | Combine focused roles with reusable procedures and least-privilege tools. |
| **Artifact types** | Pass typed, immutable outputs between steps with Markdown contracts or JSON Schemas. |
| **Workflows** | Compose phases, stages, ordered steps, parallel specialists, gates, and bounded loops. |
| **Model providers** | Map vendor-neutral model tiers to your providers and models. |
| **Sandbox profiles** | Set execution images, resource limits, isolation, network policy, caches, and tools. |
| **Approval policies** | Decide where a human acts and where deterministic low-impact gates may auto-approve. |

Start small with one agent, one typed artifact, and one human gate. Add source synchronization, checks, parallel review,
or publication only when your first path works.

## How BELTWISE works

BELTWISE is a **Kubernetes-native operator**. You define Agents, Skills, ArtifactTypes, Workflows, Repositories,
Sources, ModelProviders, SandboxProfiles, and ApprovalPolicies as code, keep them in Git, and apply them as Kubernetes
resources. Controllers reconcile those declarations into runs, checks, artifacts, approvals, and publications.

```mermaid
flowchart LR
  Config["Definitions in Git"] --> CP["Control plane<br/>Kubernetes operator"]
  Human["Intent · feedback · approvals"] --> CP
  CP -->|"run job + scoped token"| DP["Data plane<br/>OpenCode in a sandbox"]
  DP -->|"reported events + git export"| CP
  CP -->|"approved effect"| Forge["GitHub / GitLab"]
```

- **Control plane — decide and record.** The operator advances workflows, evaluates gates and evidence, issues scoped
  credentials, records observed model and tool activity, and delivers approved effects through an idempotent outbox.
  It never executes repository code itself.
- **Data plane — execute and report.** A per-run sandbox prepares the workspace and runs the agent. Its events and
  exports are untrusted input; it cannot approve a gate, write resource status, or publish on its own authority.
- **OpenCode as the agent harness.** Agents and Skills become native OpenCode configuration. OpenCode provides the
  session, tool loop, progressive skill loading, native tools, and isolated subagents; BELTWISE still controls models,
  tools, budgets, and exports.
- **A small, explicit boundary.** Run jobs, the model proxy, the scoped MCP tool surface, and the git export contract
  connect the planes without giving the runtime control-plane authority.

### Data-plane safeguards

- Enforced `bwrap` or Kubernetes sandboxes, with **gVisor by default** in clusters and no silent isolation downgrade.
- Restricted pods without ServiceAccount tokens, NetworkPolicy-limited egress, and a network canary before agent code
  starts.
- Run-scoped tokens instead of provider keys; secrets are referenced by name and key, never placed in prompts or
  resources.
- Least-privilege tools, bounded resources, profile-controlled filesystems, and untrusted export ingestion.
- Separate **observed** factory records and **reported** runtime events, with human approval required for publication.

[Read the high-level architecture guide →](docs/guide/architecture.md)

## Use the console

Create work, watch live progress, inspect artifacts and check evidence, answer agent questions, and approve or reject
gates. Select a passage to leave precise feedback or ask the producing agent a question. Export an item's design as one
readable Markdown document.

## Documentation

- [Getting started](docs/guide/getting-started.md)
- [Concepts](docs/guide/concepts.md)
- [Building blocks](docs/guide/building-blocks.md)
- [Artifacts](docs/guide/artifacts.md)
- [Create a workflow](docs/guide/workflows.md)
- [Workflow reference](docs/guide/stage-blocks.md)
- [Daily use](docs/guide/user-journey.md)
- [Troubleshooting](docs/guide/how-to/troubleshoot.md)

The public documentation deliberately focuses on user tasks rather than BELTWISE's internal design or development
process.

## Community

- [Contributing guide](CONTRIBUTING.md)
- [Code of Conduct](CODE_OF_CONDUCT.md)
- [Security and private vulnerability reporting](SECURITY.md)
- [Apache License 2.0](LICENSE)

BELTWISE is under active development. Feedback, focused examples, documentation improvements, and contributions are
welcome.

---

<div align="center">
  <strong>BELTWISE</strong><br />
  Keep the work moving. Grow the factory deliberately.
</div>
