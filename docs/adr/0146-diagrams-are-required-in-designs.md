# ADR-0146: Diagrams are required in designs

- **Status:** Accepted
- **Date:** 2026-11-30
- **Builds on:** ADR-0113 (typed artifacts, `publish_artifact`), ADR-0137/0139 (renderers, stage summaries)

## Context

The design skills ask for Mermaid (`domain-driven-design`: "Output a Mermaid class diagram"; `logical-design`: "Use
Mermaid for diagrams"), but nothing enforced it: the live `domain-model` of `spectre-…-moiqe` has none. A markdown
artifact had no contract at all — only JSON types had a schema.

## Decision

1. **A typed markdown contract on the ArtifactType.** `spec.markdown { diagrams: [{ purpose, types[] }],
   requiredSections: [] }` (typed CRD fields; `types` is an enum of Mermaid diagram keywords). Each diagram requirement
   is met by a distinct valid diagram of one of its types.
2. **Registered content checks (rule 4).** `internal/contentcheck` holds a registry; `mermaid-diagrams` and `sections`
   are registered. `publish_artifact` runs them for a markdown type with a contract and returns
   `{accepted: false, violations: [{check, message}], repair}` naming what is missing; nothing is recorded.
3. **Mermaid validation, lightweight.** There is no viable Go Mermaid parser, so a diagram is valid when its first
   statement is a known diagram type, it has at least one statement after it, and its brackets and quotes balance.
   This catches empty, truncated and mistyped diagrams, not every Mermaid syntax error (the console's renderer shows
   those).
4. **The agent is told before it publishes.** The run job's outputs carry the contract as `requirements` sentences
   (`contracts/runtime-session.md`); the data plane states them in the run's prompt.
5. **Applied to `domain-model` only**: a class (or ER) diagram of the domain and a sequence (or flow/state) diagram of
   the change — the type whose skill asks for diagrams. `implementation-plan`/`spec` are JSON/plain and their skills do
   not ask for diagrams; `logical-design` output is part of the domain model in `factory-plan`.
6. **The architect** declares `logical-design` among its own skills (the `design` step already lists
   `domain-driven-design` + `logical-design`; a step's skillRefs win) and its prompt states the diagram requirement.
   "Record decisions as ADRs" is replaced by recording decisions in the design and publishing only declared outputs.
7. **The console** shows a domain model's first diagram on the design stage's summary (a registered summary).

## Consequences

- A design without its diagrams cannot be published; the agent repairs from the named violations.
- Existing domain models are unaffected until their stage re-runs.
