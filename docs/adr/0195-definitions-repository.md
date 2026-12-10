# ADR-0195: Definitions live in their own repository

- **Status:** Accepted
- **Date:** 2026-12-05
- **Amends:** AGENTS.md §3 (layout) and rule 10 (keep definitions valid); ADR-0115 / ADR-0118 (where the authored
  definitions and their generated CRs live)
- **Builds on:** rule 22 (everything is a Resource; definitions are authored in Git and applied as CRs), ADR-0100
  (proof-based verification)

## Context

Rule 22 made every definition a CR resolved from the API server: the repository's YAML and Markdown are the source of
truth *to apply*, never a runtime input. They still lived in the factory repository, which coupled two lifecycles that
have nothing in common: the engine (Go, TypeScript, CRDs) and the configuration of one installation (which workflows,
agents, model tiers, repositories and sources a cluster runs). A change to a skill's wording went through the
factory's CI; a change to the engine was tested against whatever definitions happened to be checked in, and about 27
acceptance tests read `../../../workflows`, `skills`, `agents`, `artifacts`, `model-providers` … from disk, so the
engine's proof depended on the current content of the definitions.

## Decision

### 1. A separate, private repository owns the definitions

`ron96g/software-factory-manifests` holds every definition kind (`agents/`, `skills/`, `workflows/`, `artifacts/`,
`model-providers/`, `sandbox-profiles/`, `approval-policies/`, `tool-servers/`, `knowledge-sources/`, `repositories/`,
`sources/`), the authoring-time envelope schema (`schemas/`), the authoring tools (`validate.py`, `definitions.py`, the
definition-catalog half of `docs/gen.py`) and the generated reference catalogs. It started with a fresh history.

The factory keeps only what defines the **API**: the CRDs (`controlplane/config/crd/bases`), the engine and the user
guide. The guide index (`llms.txt`) stays generated here; the catalogs moved.

### 2. Kustomize layout

- `base/`: the environment-neutral definitions with a `kustomization.yaml` listing every applied file, the authored
  Markdown beside the **committed** generated Agent/Skill CRs (`base/generated/`, checked by `definitions.py --check`).
  `ToolServer` and `KnowledgeSource` are authored and validated but not applied (no CRD yet, C3).
- `overlays/<env>/`: the namespace and the environment-specific definitions (`repositories/`, `sources/`); first
  overlay `kind`.

Apply: `kubectl apply -k "github.com/ron96g/software-factory-manifests//overlays/kind?ref=<branch>"` (git
authenticates through SSH or the `gh` credential helper). **GitOps** (Flux or Argo CD reconciling an overlay) remains
the goal and is out of scope here.

### 3. The manifests repository proves its definitions

Its CI runs `validate.py`, `definitions.py --check`, `docs/gen.py --check`, definition tests (Python), and builds
`base` and every overlay with a pinned kustomize, validated by `kubeconform -strict` against a **vendored** copy of the
factory's CRD schemas (`crds/`, refreshed by `tools/vendor_crds.py`) whose factory commit is recorded in
`FACTORY_VERSION`. Assertions about definition *content* moved there as definition tests, each naming the factory
criterion it carries: the skill examples conform to their types' schemas (AC-C13-1, AC-C21-1, AC-C24-1), no
GitHub review vocabulary in workflows/agents/skills (AC-F1-7), `pr-context` declares `threadId` (AC-F1-6), `pr-review`
declares its follow-up phase (AC-P2-10), every Source uses a supported type (AC-C8-7), and every definition file is
listed in its kustomization.

### 4. The factory is independent of the manifests repository

No CI job checks it out and no test reads it. The engine's acceptance tests run against a **pinned fixture**
(`controlplane/test/acceptance/testdata/definitions/`: the workflows, artifact types, providers, profiles, policy,
repositories, sources, agents, skills and generated CRs they exercise), which is test data — refreshed deliberately, never
linked. `FIXTURE_SOURCE` records the manifests commit it was taken from; `tools/refresh_fixture.py <manifests checkout>`
re-copies the fixture's files from a checkout and updates it (run by hand, never by tests or CI). The connector-registry guard (AC-C8-7) reads `controlplane/cmd/testdata/sources.yaml`, one Source per
supported type; the manifests repository checks its Sources against the same list. A structural test proves the
factory holds no definitions and that no test reads one from outside its test data (AC-C32-1/2), and the fixture is
proven to apply strictly and compile (AC-C32-3).

## Consequences

- Rule 10 now applies in the manifests repository; the factory's definition of done no longer runs `validate.py` or
  `definitions.py`.
- A CRD change in the factory needs a follow-up in the manifests repository (`vendor_crds.py`, then the definitions
  that use the new fields). The two can drift; `FACTORY_VERSION` says which factory a manifests commit targets.
- The fixture can drift from the authored definitions. That is intended: the factory proves the engine against a known
  snapshot; the manifests repository proves its definitions against the API.
- Local development: install the CRDs (`make install`), then `kubectl apply -k` an overlay from a clone or from Git.
