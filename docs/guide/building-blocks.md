---
title: Building blocks
description: Configure Repositories, Sources, Agents, Skills, ModelProviders, SandboxProfiles, and ApprovalPolicies for your BELTWISE installation.
---

# Building blocks

Configure BELTWISE with namespaced Kubernetes resources. References such as `agentRef`, `skillRefs`, `workflowRef`, and
`repositoryRefs` point to resources in the same namespace. Keep your own set in Git and apply it with kubectl or your
GitOps tool.

The complete generic set is in
[`examples/quickstart/`](https://github.com/ron96g/beltwise/tree/main/examples/quickstart). Replace its names and
placeholders rather than treating it as a production configuration.

## Repository

A Repository tells BELTWISE which code an item uses, which revision and sandbox to start from, and which checks exist.

```yaml
apiVersion: factory.ai-dlc.io/v1alpha1
kind: Repository
metadata:
  name: storefront
spec:
  git:
    url: https://github.com/your-org/storefront.git
    defaultBranch: main
    secretRef: {name: github, key: token}  # omit for a public read-only clone
  workspace:
    baseRef: main
    setup:
      - npm ci
  sandboxRef: {name: node-build}
  context:
    docs: [README.md, docs/guide.md]
  checks:
    unit-tests:
      command: npm test
      description: Unit tests pass
  verification:
    requiredChecks: [unit-tests]
```

Use a narrowly scoped token. `secretRef` is needed for private cloning or publication, not for every public read-only
repository. On GitHub you can use a GitHub App instead of a token: replace `secretRef` with an `auth` block (see
[Connect and sync a source](how-to/sync-from-a-source.md#or-authenticate-as-a-github-app)). Add setup commands only when the agent or checks need their dependencies installed.

## Source

A Source imports work and supplies defaults to the resulting WorkItems. This example imports labelled GitHub issues:

```yaml
apiVersion: factory.ai-dlc.io/v1alpha1
kind: Source
metadata:
  name: product-requests
spec:
  type: github
  connection:
    repo: your-org/storefront
    secretRef: {name: github, key: token}
  sync:
    mode: poll
    pollInterval: 10m
    filter:
      labels: [beltwise]
    bidirectional: true
  defaults:
    workflowRef: {name: guided-review}
    repositoryRefs: [{name: storefront}]
```

Create its Secret separately:

```bash
printf '%s' "$GITHUB_TOKEN" | kubectl create secret generic github --from-file=token=/dev/stdin \
  --dry-run=client -o yaml | kubectl apply -f -
```

Supported forge source types are:

| Type | Imports |
|---|---|
| `github` | GitHub issues |
| `github-pr` | GitHub pull requests, pinned at their head revision |
| `gitlab` | GitLab issues, including self-managed GitLab with `connection.url` |
| `gitlab-mr` | GitLab merge requests, including self-managed GitLab |
| `manual` | WorkItems you create directly; no synchronization |

`bidirectional: true` permits source comments for clarifications and answers. Other writes are separate capabilities:
`writeBack.issues`, `writeBack.pullRequestReviews`, and `writeBack.replyVisibilities`/`transitions` where relevant.
Start read-only and enable only the writes your workflow needs. See [Connect a source](how-to/sync-from-a-source.md).

## Agent

An Agent owns a role, system prompt, model tier, skills, and maximum tools.

```yaml
apiVersion: factory.ai-dlc.io/v1alpha1
kind: Agent
metadata:
  name: repository-guide
spec:
  role: Repository guide
  model: {tier: reasoning}
  skillRefs: [{name: repository-briefing}]
  tools: [publish_artifact, read, grep, glob]
  maxSteps: 20
  humanCounterpart: {role: tech-lead}
  prompt: |-
    You help a newcomer understand a repository.
    Read the declared inputs, inspect only relevant files, and ground every finding in a file citation.
    Publish the declared project-brief. Never edit files or invent missing information.
```

Common tools include `read`, `grep`, `glob`, `edit`, `write`, `shell`, and `publish_artifact`. Give a read-only agent no
write or shell tools. `maxSteps` bounds model/tool iterations. `mode` can be `primary`, `subagent`, or `all`; use a
subagent for an isolated exploration whose report returns to its parent.

## Skill

A Skill is a reusable procedure shared by agents or steps.

```yaml
apiVersion: factory.ai-dlc.io/v1alpha1
kind: Skill
metadata:
  name: repository-briefing
spec:
  description: Research a repository and write a concise, cited project brief.
  instructions: |-
    1. Read the signal and identify the requested outcome.
    2. Inspect the repository's documentation and only the relevant source files.
    3. Publish project-brief with Summary, Findings, and Recommendations sections.
    4. Cite evidence and distinguish observations from suggestions.
```

Write a clear description: an agent sees that description when deciding whether to load the full instructions. A step's
`skillRefs` override the Agent's default skills for that step.

## ModelProvider

A ModelProvider maps model tiers to real models and references, rather than contains, a credential.

```yaml
apiVersion: factory.ai-dlc.io/v1alpha1
kind: ModelProvider
metadata:
  name: openai
spec:
  type: openai-compatible
  baseUrl: https://api.openai.com/v1
  secretRef: {name: openai, key: api-key}
  default: true
  models:
    reasoning: your-reasoning-model
    coding: your-coding-model
    fast: your-fast-model
```

Replace all three model values with models your endpoint actually serves. For independent reviews, a tier can contain
candidates tagged with model families:

```yaml
models:
  reasoning:
    - {model: model-from-family-a, family: family-a}
    - {model: model-from-family-b, family: family-b}
```

A review step can then set `model.differFrom` to the implementation stage. If only one family is usable, BELTWISE keeps
the fallback visible rather than pretending diversity exists.

## SandboxProfile

A SandboxProfile declares execution limits and capabilities for agents and checks that need them.

```yaml
apiVersion: factory.ai-dlc.io/v1alpha1
kind: SandboxProfile
metadata:
  name: node-build
spec:
  image: ghcr.io/ron96g/beltwise-runner-node:main
  resources: {cpu: "2", memory: 4Gi, pids: 512, timeout: 30m}
  network:
    mode: none
  filesystem:
    workspace: /workspace
    rootReadOnly: true
    tmpfs: [/tmp]
  isolation: {class: gvisor}
  caches:
    - {name: npm, env: NPM_CONFIG_CACHE}
```

Use network `none` by default. `allowlist` can name required hosts, but cluster network enforcement differs by backend;
verify it in your environment. `gvisor` is the default Kubernetes isolation. `runc` requires an explicit
`acceptWeakerIsolation: true`; an unavailable requested class is refused rather than silently downgraded.

On the kubernetes backend, an agent run uses the profile's image directly, so it must contain the factory runner: a
stock toolchain image never does. Use a published `ghcr.io/ron96g/beltwise-runner-<toolchain>` image (`go`, `node`, or
`python`), or build your own `FROM` one if you need a different tool version.

## ApprovalPolicy

An ApprovalPolicy can approve only gates that explicitly reference it. Begin in `dry-run`:

```yaml
apiVersion: factory.ai-dlc.io/v1alpha1
kind: ApprovalPolicy
metadata:
  name: documentation-only
spec:
  mode: dry-run
  selector:
    gateTypes: [human-approval]
    workflows: [guided-review]
    stages: [brief]
    repositories: [storefront]
  rules:
    - signal: changed-paths
      allow: ["docs/**", "*.md"]
      deny: ["docs/private/**"]
    - signal: diff-size
      maxFiles: 5
      maxLinesChanged: 200
```

Then reference it from the gate with `policyRefs: [documentation-only]`. All rules must pass; unknown or erroneous
signals fail closed. A policy never rejects, answers clarifications, merges a change request, or bypasses a gate that
does not reference it. Switch to `enforce` only after reviewing dry-run outcomes.

## Apply a complete set

Use Kustomize to keep the set together:

```yaml
# kustomization.yaml
resources:
  - artifact-types.yaml
  - agents.yaml
  - skills.yaml
  - sandbox-profiles.yaml
  - model-providers.yaml
  - repositories.yaml
  - workflows.yaml
  - sources.yaml
```

```bash
kubectl apply --dry-run=server -k .
kubectl apply -k .
```

Next: define [Artifacts](artifacts.md), compose a [Workflow](workflows.md), and
[create a WorkItem](how-to/create-a-work-item.md).
