# ADR-0215: Public quickstart examples and a user-only documentation surface

- **Status:** Accepted
- **Date:** 2026-12-08
- **Amends:** ADR-0195 §1/§4 and `AGENTS.md` rules 10/22 only where they prohibited every example definition from the
  factory repository

## Context

BELTWISE is becoming a public open-source project. Its installation must not depend on the private
`software-factory-manifests` repository, which contains personal repositories, sources, and workflow configuration.
Users and their agents also need one public, task-oriented documentation surface; internal design history and proof
registries are not useful onboarding material.

## Decision

1. `examples/quickstart/` may contain a **small, generic, maintained example configuration** for a local installation.
   These examples contain no personal repository, source, credential, or workflow configuration. They are applied to
   the API server like every other definition and are never read by the control plane from the filesystem at runtime.
2. The private manifests repository remains the source of truth for the maintainer's own installation. The engine and
   its tests remain independent of it. The public examples are validated directly against this repository's CRDs and
   workflow compiler.
3. `docs/guide/`, `llms.txt`, `llms-full.txt`, and the GitHub Pages site are **user-only** documentation. They explain
   installation, configuration, building blocks, workflows, artifacts, and daily use. Architecture notes, ADRs,
   acceptance criteria, roadmaps, and milestone history remain in the repository for contributors but are excluded
   from the public navigation and agent bundles.
4. Public links target `https://github.com/ron96g/beltwise` and `https://ron96g.github.io/beltwise/`. Publishing and
   the repository rename are deliberate later operations, not side effects of adding the documentation.

## Consequences

- A fresh user can install the generic example without access to private manifests, then replace the example
  repository, provider, and workflow with their own resources.
- Public examples are maintained compatibility surface: strict apply and workflow compilation are acceptance-tested.
- There are two documentation audiences with separate entry points. The public guide is not an index of internal
  engineering material; `AGENTS.md` remains the contributor entry point.
