# ADR-0217: Conventional commits and semantic-release

- **Status:** Accepted
- **Date:** 2026-12-10

## Context

Releases and image tags were cut by hand, and commit messages followed a convention only loosely. A public
distribution needs versioned releases with notes, and versioned images that match them.

## Decision

1. **Conventional Commits are required.** commitlint (`@commitlint/config-conventional`, `commitlint.config.mjs`) checks
   every commit: locally through a husky `commit-msg` hook (installed by `npm install` at the repository root), and in
   CI (`.github/workflows/commitlint.yml`) on a pull request's commits, its title (the squash-merge message) and pushed
   commits. Scopes name a milestone item or an area, so their case is free (`feat(M41): …`, `fix(C34,K3): …`).
2. **semantic-release versions the repository** (`.releaserc.json`, `.github/workflows/release.yml`): `main` publishes
   `vX.Y.Z`, `next` publishes `vX.Y.Z-next.N` prereleases. It creates the tag and a GitHub release with notes; it
   commits nothing back (no changelog file, no version bump in a manifest).
3. **A release builds its images.** A tag pushed with `GITHUB_TOKEN` triggers no workflow, so the release workflow
   calls `images.yml` with the version, which tags the GHCR images with it beside the branch and commit tags.

## Consequences

- The root `package.json` holds only repository tooling; the planes keep their own packages.
- History before this ADR is not checked (CI lints only new ranges; a forced push is not linted).
- A commit that is not `feat`/`fix`/breaking releases nothing.
