# ADR-0167: Release rollout — a release opens a reviewed config change on the config repository

- **Status:** Accepted (direction and design; implemented after F1/F2 — see §8)
- **Date:** 2026-12-01
- **Builds on:** ADR-0163 (forge neutrality, F1/F2), ADR-0161/0164 (pull request feedback loop), ADR-0162 (Done means
  published), ADR-0115 (definition CRDs), ADR-0122/0127 (writable checkout, candidate commits), ADR-0135 (human gates)

## Context

`factory-plan` ends when its pull request is merged (ADR-0161). Shipping does not end there: a maintainer cuts a
**release** of the code repository (e.g. `telekom/controlplane` on GitHub), and the release reaches an environment only
when a **separate, declarative config repository** — hosted on **GitLab** — is updated with the new image tags and any
configuration the release needs. Today that is done by hand. The factory should prepare that change, let a human review
it **inside the factory**, and only then open the merge request.

A release bundles many changes and is cut by a human, so it is its own unit of work, not a continuation of one
`factory-plan` item.

## Decision

### 1. A new workflow, triggered by a release

A `github-release` source type (registered like `github-pr`, ADR-0129) turns each **published** release of a code
repository into a WorkItem of the new `release-rollout` workflow, pinned at the tag's commit (`spec.revision`).
Drafts and pre-releases are ignored unless the Source opts in. Re-syncs never create a second item for the same
release (the release id is the external id).

```mermaid
flowchart LR
  R[GitHub release published] -->|github-release source| W[WorkItem: rollout vX.Y.Z]
  W --> A[analyze-release]
  A --> P[prepare-config-change]
  P --> G{rollout-review<br/>human gate on the exact diff}
  G -->|approve| MR[publish: open the GitLab MR<br/>via the outbox]
  G -->|reject + reason| P
  MR --> F[await-mr-feedback<br/>M37 loop]
  F -->|merged| D[Done]
  F -->|closed| C[Closed]
```

### 2. `DeploymentTarget` — a new definition kind

The relation between a code repository and the config repository is a **typed definition CRD** (rule 22), authored in
Git and applied as a CR, never discovered by an agent:

```mermaid
classDiagram
  class DeploymentTarget {
    spec.codeRepositoryRef
    spec.configRepositoryRef
    spec.environment
    spec.baseBranch
    spec.images[]
    spec.configPaths[]
    spec.reviewers
  }
  class ImageRef {
    component
    image
    file
    path
    format
  }
  class Repository {
    git.url
    git.secretRef
  }
  DeploymentTarget "1" --> "1" Repository : codeRepositoryRef
  DeploymentTarget "1" --> "1" Repository : configRepositoryRef (GitLab)
  DeploymentTarget "1" --> "*" ImageRef : images
```

- `environment` — the target environment (e.g. `dev`); one DeploymentTarget per code repo × environment.
- `images[]` — per component: the image name, the file in the config repo and the **path** of the tag/digest inside
  it (`format`: a registered editor — e.g. `yaml-path`, `kustomize-images`, `helm-values` — rule 4).
- `configPaths[]` — the files or directories the agent may change for configuration (anything else is refused).
- `baseBranch` — the config repo branch the MR targets.

`ModelProvider`-style resolution: the control plane resolves it from the API server; validation rejects a target whose
repositories do not exist or whose config repository host has no registered implementation (ADR-0163).

### 3. Two kinds of change, produced differently

- **Image tags are computed by factory code, not by an agent.** A registered `release-images` resolver reads the
  release (tag, and — per a typed Source setting — the image digests from the release's assets or the registry) and
  the target's `images[]`, and edits exactly those paths through the registered editor. Deterministic, idempotent,
  reviewable; a model cannot mistype a tag.
- **Configuration is proposed by an agent.** A `prepare-config-change` step works in a writable checkout of the config
  repository (C6) restricted to `configPaths[]`, with inputs: the release notes, the merged pull requests since the
  previous release, the factory items whose pull requests the release carries (their plans/specs/decisions), and the
  current config. It publishes a typed `config-change-proposal` (per change: file, what, why, the PR/item it comes
  from, risk) and its edits become the candidate commit.

The resulting candidate is **one diff** on the config repository: the code-made tag edits first, the agent's edits on
top.

### 4. The human reviews the exact diff in the factory

The `rollout-review` gate (`human-approval`, approvers by role) shows the release summary, the
`config-change-proposal`, and the **exact diff** to the config repository (files, hunks, the computed tags). Approve →
publish. Reject with a reason → `prepare-config-change` runs again with the reason (M25/M29 mechanics). Nothing is
written to GitLab before approval (rule 8).

### 5. Publishing to GitLab

The `pullRequest` effect (ADR-0161: one change request per item, never force-pushed, idempotent find-before-open)
opens a **merge request** on the config repository through the **GitLab repository host** (F2): branch
`factory/rollout-<release>-<environment>`, title/body from a `pr-description` (C24) adapted to rollouts (release, image
changes, config changes with reasons, the reviewer checklist). The body links the release and the factory items.

### 6. After the merge request

The item reuses the M37 loop unchanged: watch the MR (GitLab watcher registered for the host type, ADR-0164 settle
window), triage feedback with a human gate, update the same MR, reply per discussion; **merged → Done**, **closed →
Closed**.

### 7. Scope (MVP, rule 13)

- **First environment only.** One DeploymentTarget environment per release (e.g. `dev`). Promotion to later
  environments (an MR per environment after the previous is merged) is a later increment; `environment` is the seam.
- Releases are created by humans; the factory never creates a release.
- Rollback is out of scope (a later workflow; the MR's revert is the human path).

### 8. Sequencing

1. **F1** — neutral forge seams (ADR-0163).
2. **F2** — GitLab: repository host (push a branch, find/open/update an MR, watch an MR: discussions, approvals, merge
   state, pipeline status), registered by host type; proven against a fake GitLab server.
3. **R1** — this workflow: the `github-release` source, the `DeploymentTarget` kind, the image editor registry and the
   `release-images` resolver, the `config-change-proposal` type and its agent/skill, the `release-rollout` workflow,
   the diff view at the gate, acceptance tests end to end with fake GitHub + fake GitLab.

## Consequences

- A release reaches the first environment through one reviewed MR the factory prepared; the human reviews it once in
  the factory and again (as usual) on GitLab.
- The config repository becomes a factory-managed target: its layout must be described in `DeploymentTarget`s.
- R1 depends on F1/F2; it cannot start before GitLab support exists.
- Traceability: a release item lists the factory items it carries, and each MR links back.
