# ADR-0216: The public guide includes high-level architecture

- **Status:** Accepted
- **Date:** 2026-12-08
- **Amends:** ADR-0215 §3 (the public documentation exclusion for architecture notes)

## Context

The OSS user guide initially excluded architecture along with ADRs, acceptance criteria, and milestone history. Users
also need a mental model to configure BELTWISE safely: which component has authority, where OpenCode runs, what the
operator reconciles, and which safeguards constrain the data plane. Excluding every architectural explanation made that
guidance harder to understand.

## Decision

`docs/guide/architecture.md` may explain the **high-level** Kubernetes-native operator, everything-as-code model,
control-versus-data-plane responsibilities, four boundary contracts, OpenCode harness, and concrete data-plane security
measures. It is user documentation and is included in the site and agent bundles.

Low-level design notes, implementation history, ADRs, threat-model details, acceptance criteria, and milestone material
remain internal and excluded. The public page links to task-oriented configuration pages, not to those documents.

## Consequences

- README, the public site, `llms.txt`, and `llms-full.txt` can explain authority and execution boundaries consistently.
- The user documentation can answer “why is this safe to configure this way?” without becoming contributor
  documentation.
