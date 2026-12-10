# ADR-0184: Runs follow the repository's contribution rules (instructions, commits, pre-commit hooks)

- **Status:** Proposed
- **Date:** 2026-12-03
- **Supersedes (when accepted):** the unused `Repository.spec.publication.commit {hooks, convention}` (ADR-0092's
  publication commit was never built in v2)
- **Amends (when accepted):** ADR-0122 §2 (the exporter's fallback commit), ADR-0154 (the toolchain cache provisions
  hook environments), ADR-0156 (a failed `commit-hooks` check is a `check: failed` signal), ADR-0176 (`finish`
  corrections)
- **Builds on:** rules 18, 19, 22; ADR-0118 (OpenCode loads `AGENTS.md` natively), ADR-0151 (checks build in a
  writable throwaway checkout), ADR-0161 (the factory pushes `factory/<item>`)

## Context

A run respects a repository's style only partly:

- OpenCode loads `AGENTS.md` natively. `CONTRIBUTING.md`, style guides and similar documents reach the agent only if
  it happens to read them.
- If the agent leaves changes uncommitted, the exporter commits them as `software factory run` by
  `software-factory`. If the agent commits itself, the message is whatever it writes. Nothing checks it, and the
  control plane pushes the commits as they are. A repository that requires Conventional Commits gets
  non-conforming history.
- The repository's pre-commit hooks (commit message lint, secret scanning, licence headers, formatters) never run.
  A fresh clone has no installed hooks, and runs have no network to fetch hook environments.
- `Repository.spec.publication.commit {hooks, convention}` is authored (`repositories/repositories.yaml`) but has no
  consumer.

The split is already right: the agent commits inside the sandbox, the export is a git bundle, and the control plane
ingests it into its mirror and pushes from there with a token the sandbox never sees. What is missing is a generic
way to (a) tell the agent the repository's rules, (b) give it the repository's own hooks to commit with, and
(c) enforce those hooks before anything is pushed. Hard-coding a convention per repository does not scale.

## Decision

### 1. The repository declares the agent's startup instructions

`Repository.spec.agentContext.instructions` is a typed, bounded list of repository-relative paths or globs (e.g.
`CONTRIBUTING.md`, `docs/style/*.md`). The run job carries it, and the runner materializes it into the run's OpenCode
config (`instructions`), so OpenCode loads those files from the checkout **inside the sandbox** at startup, beside
`AGENTS.md`. The factory never reads them on the host (rules 18, 22). Their content is untrusted repository content,
like `AGENTS.md`: it can guide the agent but grants nothing. Limits on the file count and total size apply, and a
missing file is skipped and recorded.

### 2. Pre-commit hooks are installed in the run's checkout

When the repository has a hook configuration (initially `.pre-commit-config.yaml`; detected through a registry of
hook frameworks, e.g. `pre-commit`, later `husky`/`lefthook`), the session installs the hooks into the run's
checkout **inside the sandbox**. Commits the agent makes there run the repository's hooks and give it immediate
feedback.

Hook environments need network to install, and runs have none. So they are provisioned through the per-profile
toolchain cache (ADR-0154): an installer runs inside a sandbox of the repository's profile that has the profile's
network, is serialized per profile, and is keyed by a hash of the hook configuration. Runs and checks mount the
cache read-only. If provisioning fails, it is an infrastructure failure, reported like a tool that was not
provisioned.

The hooks installed in the run are a convenience and not the guarantee: the agent can always use `--no-verify`.

### 3. The agent commits; `finish` refuses a dirty tree

The exporter's fallback commit (`software factory run`) is removed. `finish` checks whether the checkout has
uncommitted changes (after the factory excludes) and returns them as a correction ("commit your change following
the repository's rules"), using the ADR-0176 mechanism. A run that still ends dirty is an incomplete attempt.
Commits keep the agent's message. The author and committer identity is set by the factory (configurable per
repository, default `software-factory`), never read from workload git config.

### 4. A generic `commit-hooks` check enforces the hooks on the exported commits

A registered check type `commit-hooks` runs in a check sandbox of the repository's profile (ADR-0151), from the
exported commit, using the cached hook environments:

- the files stage: `pre-commit run --from-ref <base> --to-ref <candidate>` (or the equivalent for the detected
  framework);
- the message stage: the `commit-msg` hooks for every new commit between the base and the candidate.

A repository with a hook configuration gets the check automatically as a readiness check of every Unit and before
publish. A failure is a `check: failed` signal: the Unit is retried with a `check-failures` input that names the
failing hooks and commits (ADR-0156). The agent may need to rewrite commit messages in its checkout (amend or
rebase its own commits since the base), which is allowed inside the sandbox.

### 5. The factory pushes only commits that passed

The `pullRequest` effect pushes the candidate only if `commit-hooks` passed on that exact commit. Otherwise the
publication is refused with the check named. The factory never rewrites or squashes the agent's commits; the hooks
define what valid history looks like. Pushing stays the control plane's job (rule 19).

`Repository.spec.publication.commit` is removed, because the repository's own hook configuration replaces it.

## Consequences

- Any convention a repository enforces with hooks (Conventional Commits, gitleaks, REUSE, formatters, linters) is
  followed and checked without factory code per convention.
- A repository without a hook configuration behaves as before, except that the agent now has to commit itself.
- Hook environments cost one provisioning per profile and configuration hash. A hook that needs network at run time
  fails in the no-network run sandbox, but still runs in the check if the profile allows network.
- The hooks are repository code and run only inside sandboxes, so rule 18 holds.
- Loops and restarts add commits on top of earlier ones, so history can get long. Squashing is out of scope; a
  repository that wants it can squash-merge.

## Open questions

- Whether the check runs once per Unit or only on the item's candidate before code review (cost vs fast feedback).
- Whether `agentContext.instructions` should also apply to checks or only to agent runs (proposed: agent runs only).
- Support for hook frameworks beyond `pre-commit`, and whether a repository can switch the check off.
