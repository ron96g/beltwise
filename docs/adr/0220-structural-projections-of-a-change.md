# ADR-0220: Structural projections of a change

- **Status:** Proposed (item SP1)
- **Date:** 2026-12-11
- **Builds on:** ADR-0080 (sandboxed execution), ADR-0137 (artifact renderer registry), ADR-0151/ADR-0155 (readiness
  checks, scope), ADR-0157 (`check-evidence` and input producers), ADR-0163 (forge neutrality), ADR-0166
  (`change-summary`), ADR-0180 (approval policies)
- **Inspired by:** [githubnext/projections](https://github.com/githubnext/projections) (GitHub Next, MIT, pre-1.0)

## Context

The factory asks humans to approve a candidate commit at the code review, the verification candidate review and the
ship gate. What they see is the plan, artifacts, check evidence and `change-summary`, which gives paths and line
counts but no content (ADR-0166). For a large change, none of these answers the questions an approver actually has:
*did the public API change, did a CRD schema change, does the dependency graph or a pipeline look different?* The only
way to answer them today is to read the diff, which the factory exists to avoid.

Approval policies (ADR-0180) have the same gap. `diff-size` and `changed-paths` are weak proxies for impact. A
signal such as "no exported API changed" would be a much better reason to auto-approve.

GitHub Next's *Projections* formalises a useful pattern for this:

- an **extractor** turns the code at one commit into a JSON description of its structure;
- a deterministic **comparator** diffs the base and head extractions (built-in rules, or custom ones in CEL);
- a **renderer** draws the extraction and the comparison in a browser.

The tool itself is pre-1.0 with breaking changes expected. It is built around a GitHub Action and a VS Code
extension, and its extractors assume they may run anything, including booting a server. Adopting it as a dependency
would conflict with rules 13, 18 and 24. Adopting the pattern does not.

## Decision

1. **Borrow the pattern, not the tool.** The factory gets a native *projection* concept made of the three roles
   above, each mapped to an existing primitive. Projections' formats and packages are not dependencies. Whether to
   reuse its extractors or renderers is an open question (below), answered only after the spike.

2. **A projection is declared on the Repository.** A typed `Repository.spec.projections[]`
   `{name, extractor: {type, …}, comparator?: {rules[]}, sandboxRef?}` lists the projections for that repository.
   Extractor types are resolved through a registry (rule 4). The first two types are:
   - `go-public-api`: the exported identifiers of each Go package, with their signatures;
   - `crd-schema`: the OpenAPI schema of each CRD under the configured paths.

   Both read source code only. Neither builds nor runs the workload.

3. **Extraction is a check.** An extraction runs as a `CheckRun` (purpose `projection`) inside the sandbox under the
   repository's `SandboxProfile` (rule 18), once against the pinned base and once against the candidate commit. It
   reuses the check's scope tiers (ADR-0155, ADR-0206), so a change that touches no relevant module produces
   "unchanged" without running anything. The JSON output is bounded, schema-validated and recorded as evidence. The
   extraction is untrusted input (rule 19).

4. **Comparison happens in the control plane.** A pure Go package, `internal/projection`, compares two extractions
   into a typed comparison: entities added, removed or changed, each with a `breaking` flag where the extractor type
   defines one. There is a built-in default comparator per extractor type. Custom rules are CEL expressions
   (`cel-go`), evaluated under a cost budget. The comparator never runs workload code.

5. **The result is a `structure-diff` artifact.** A produced input (ADR-0157 input-producer registry) builds a
   versioned, JSON-Schema-typed `structure-diff`: commits, and per projection its extractor type, its scope and the
   comparison. It is produced once per round, from the newest live projection CheckRuns of the candidate. If an
   extraction is missing or failed, it is recorded as missing and never fabricated. Workflows declare it as an input
   wherever a reviewer, the verifier or the `describe-change` step needs facts instead of a raw diff.

6. **Humans see it at the gate.** A `structure-diff` renderer is registered in the console's renderer registry
   (ADR-0137). It shows a summary (counts and breaking changes) and a per-projection table, which can be expanded into
   a graph where the type supports one. It appears wherever the gate's covered artifacts are shown, and its summary
   appears in the pull request description's reviewer checklist. No forge-specific code is involved (rule 24).

7. **Policies can use it.** A new approval-policy signal, `structure`, can require for example `breaking: 0` or
   `projections.<name>.changed: false`. It fails closed when the artifact is missing or incomplete (ADR-0180).

## Consequences

- Approvers get a deterministic, structural view of a change without reading the code. Agents get the same facts as
  input.
- Policies gain an impact signal that is far stronger than diff size.
- The cost is one more check pair per projection per round. This is bounded by scope and cheap for source-only
  extractors.
- Extractors that need to build or boot the application are not covered yet. They would need a profile with network
  access or caches, and they are deferred.
- One new ArtifactType, one Repository field, one extractor registry, one comparator package, one renderer and one
  policy signal are added. No new kind is added.

## Open questions

1. Should the extraction format be compatible with Projections' JSON, so its renderers or built-ins can be reused, or
   should it be our own schema? Decide after the spike, based on its stability at that time.
2. Should projections be declared per Repository only, or also per Workflow stage?
3. Should a `breaking` comparison automatically raise a finding in the code review, or stay information for the human?
4. Should graph renderers be part of this item, or come later? The MVP is tables.

## Plan

Item **SP1** (AGENTS.md §4, "Later: structural projections"): the `go-public-api` and `crd-schema` extractors, the
default comparators, `structure-diff`, the console renderer, and `factory-plan`'s code review and verification
candidate review declaring it as an input. The `structure` policy signal and CEL custom rules follow in SP2.
