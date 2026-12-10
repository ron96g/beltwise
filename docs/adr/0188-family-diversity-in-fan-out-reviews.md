# ADR-0188: Family diversity in fan-out reviews (start simple)

- **Status:** Accepted (implemented with item MM1, after P1)
- **Date:** 2026-12-03
- **Amends:** ADR-0181 §4 (fan-out spreads branches across families), ADR-0170 §1 (branches, `raisedBy`)
- **Builds on:** rules 14, 17; ADR-0178 (recovery classes)

## Context

The goal is a team of specialists (ADR-0170) whose review is more accurate because it does not share the
implementer's model bias (ADR-0181). Combining the two ADRs left a few rules undefined. This ADR fixes only those
needed for that goal and defers the rest.

## Decision

### 1. `differFrom` wins over `spread`

A fan-out step's `differFrom` families are removed from the pool **before** branches are spread. The remaining
families are assigned round-robin in branch declaration order × family pool order, which is deterministic, so a
restart gives each branch the same family again.

- `factory-plan` code-review with two families: every specialist and the judge run on the family that did **not**
  implement.
- `pr-review` (no factory implementer): specialists are spread over all families; the judge has no `differFrom`.
- Nothing left after removal, or one family only: fall back to the full pool and record `diversity: unmet` with the
  reason (ADR-0181 §2). Never blocks.

### 2. Families in `raisedBy` are observed

MM1 obligation: P1 only reserves `raisedBy[].family` (and refuses it from an agent); MM1 must write it at publish.

The judge cites branches by **name** only. At `publish_artifact`, the control plane resolves each name to that
branch run's `status.model.family` and writes it into the report (rule 14). An unknown branch name is a repair error.
The report states which families reviewed and the judge's family; it makes **no cross-family agreement claim**
(different specialists agreeing is not model agreement).

### 3. Simplifications

- When `spread` is set, branches may not declare their own `model.tier` (admission refuses it); one tier, one pool.
- Retries follow ADR-0178 unchanged: an infrastructure retry keeps the branch's model. The `fan-out-summary` names the
  family of every failed branch, so a lost specialty is visible.

### 4. Deferred (extend when needed)

- `replicas: families` (one specialty on several families) for real cross-family agreement.
- Per-tier spread with branch-level tiers.
- Re-selecting another family when a provider is down.
- Per-provider concurrency limits.

### 5. Order

P1, then MM1 (including this ADR), then A2.

### 6. Starting configuration

- **One provider: GitHub Copilot.** It already serves several families (`opencode models`, 2026-12-03): Claude
  (`claude-opus-5.5`, `claude-sonnet-5.5`, `claude-haiku-5.5`), GPT (`gpt-6.2-sol`, `gpt-6.1-sol`, `gpt-5.3-codex`, …),
  Gemini (`gemini-4-neon`, `gemini-3.8-flash`, …), Grok (`grok-4.7`) and MAI (`mai-code-2`). Diversity is met
  without a second provider. The first pool lists two families per tier, for example:

  ```yaml
  models:
    reasoning:
      - { model: claude-opus-5.5, family: anthropic }
      - { model: gemini-4-neon,   family: google }
    coding:
      - { model: claude-opus-5.5, family: anthropic }
      - { model: gemini-4-neon,   family: google }
    fast:
      - { model: claude-haiku-5.5,  family: anthropic }
      - { model: gemini-3.8-flash,  family: google }
  ```

  The proxy speaks `/chat/completions`. On Copilot, the current GPT models, Grok and `mai-code-1.1-flash` are served
  only through `/responses` (`GET /models`, `supported_endpoints`), so they cannot be candidates until the proxy
  supports that API. Which model is used per tier is configuration on the `ModelProvider`, not a decision of this ADR.

  **Amended by ADR-0189 (2026-12-03).** Verified against Copilot with the factory's own identity (the proxy sends no
  integration id): Gemini is not offered to it at all, `mai-code-2` is listed but refused at a call, and the GPT
  models it accepts on chat completions (`gpt-4.1`, `gpt-4o`) are too old to be a useful second family. Until MM3
  (the proxy speaks `/responses`, ADR-0189 §4, which makes `gpt-6.x` the second family) the `github-copilot`
  provider is **Claude only** (reasoning/coding `claude-opus-5.5`, fast `claude-haiku-5.5`, family `anthropic`), so
  `differFrom` and spreads run with `diversity: unmet` and a `ModelDiversityUnmet` Warning, never blocked. The example
  above shows the intended shape once a second family is reachable.

  **Amended by MM3 (ADR-0189 §4, 2026-12-03).** The proxy now reaches `/responses`, so the `github-copilot` provider
  lists two families per tier: reasoning/coding `claude-opus-5.5` (anthropic, chat completions) + `gpt-6.2-sol`
  (openai, responses), fast `claude-haiku-5.5` + `gpt-6-luna` (both verified with real calls under the factory's
  identity, incl. parallel tool calls). `differFrom` and spreads are met again.
- **Specialists:** the four generic ones of ADR-0170 (security, correctness, design, API compatibility). They will
  become repository-specific later (seam: per-repository specialist sets, not built now).
- **Accuracy is judged by humans** at the review gate; no metric is built now.

## Consequences

- Reviews in `factory-plan` never share the implementer's family when two families exist; `pr-review` spreads its
  specialists across families.
- Every family shown in a report is observed, not reported.
- With one family configured, behaviour is unchanged and recorded `unmet`.

## Implementation notes (MM1)

- `model.differFrom`/`spread` are on **steps** (`StepModel`); a single-agent stage has no `model` field, so it cannot
  declare `differFrom` yet (every review/verify/judge in the authored workflows is a step).
- The CRD's CEL rule refuses `spread` on a step that is not a fan-out; refusing branch-level tiers with `spread` in CEL
  exceeded the API server's rule-cost budget, so the compiler and `validate.py` refuse it (there is no Workflow webhook).
- `ModelProvider.spec.models.<tier>` is a string or a list, so its schema node is scoped open
  (`x-kubernetes-preserve-unknown-fields` on the tier value only); the shape is checked when the control plane decodes
  it and by `validate.py`.
- The report's own (judge) family is the judge run's `status.model.family`; it is not copied into the report.
- `agentModels` (ADR-0028) still resolves only for a request naming an agent; a run with a chosen model is routed to it.
- The console family chip and per-family metrics are not built (ADR-0181 §3 consequence; a later increment).
- The proxy keeps one HTTP upstream; choosing the upstream per provider type is deferred until a second type is used.
- `StampFamilies` drops any `raisedBy[].family` the model wrote and sets it only from the observed branch run; the P1
  validator refuses an agent-supplied family before it runs.
