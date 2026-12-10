# ADR-0181: Model family diversity across providers

- **Status:** Accepted (implemented as item MM1); §4 amended by ADR-0188 and ADR-0207
- **Date:** 2026-12-03
- **Amends:** ADR-0014 (tiers map to models), ADR-0028 (per-agent models), ADR-0116 §1 (a tier resolves through one
  provider), ADR-0170 (fan-out branches)
- **Builds on:** rules 4, 14, 17, 22; ADR-0118 (the run job carries `tier:<tier>`), ADR-0145 (transcripts)

## Context

Today, a run's tier resolves through **one** `ModelProvider` (the first default whose secret resolves) to **one**
model. Every agent of an item therefore runs on the same model family. This weakens review: a model that reviews its
own family's code shares that code's blind spots. Comparable frontier models from different vendors (for example,
Anthropic's Sonnet/Opus and OpenAI's Sol) are available. Some providers offer more than one family (GitHub Copilot
serves both). Others offer only their own family (Anthropic and OpenAI directly).

The goal is that review, verification and judging run on a **different model family** than the one that wrote the
code, whenever more than one family is configured. Rule 17 still holds: agents and workflows never name a vendor or a
model.

## Decision

### 1. A tier maps to tagged candidates, possibly across providers

`ModelProvider.spec.models.<tier>` accepts either the existing string or a list of **candidates**:

```yaml
spec:
  models:
    reasoning:
      - { model: claude-opus-5.5, family: anthropic }
      - { model: sol,             family: openai }
    coding:
      - { model: claude-sonnet-5, family: anthropic }
      - { model: sol,             family: openai }
```

`family` is a free, operator-chosen label (`anthropic`, `openai`, `google`, …). A family groups models that share
training lineage, and it is the unit of diversity. A plain string stays valid and means one candidate with
`family: <provider name>`. Existing providers keep working unchanged.

The **candidate pool** for a tier is the union of the candidates of every usable `ModelProvider`: one whose
`secretRef` resolves, ordered as today (defaults first, then by name). Each candidate carries its provider. Anthropic
direct and OpenAI direct can therefore together offer two families, and Copilot alone can offer both. When the same
family is available from two providers, the earlier provider wins. ADR-0028's `agentModels` override still applies
first and pins that agent; its family is the provider's family, or the candidate's family when the model is listed.

**Example: separate subscriptions.** With two providers, `anthropic` (`models.coding: claude-sonnet-5`, family
`anthropic`) and `openai` (`models.reasoning: sol`, family `openai`), each with its own `secretRef`, the pools are as
follows. The `coding` pool contains Sonnet via `anthropic` and Sol via `openai`, and the `reasoning` pool is built the
same way. `implement` runs on Sonnet through the Anthropic subscription. `code-review` with `differFrom: [implement]`
avoids the `anthropic` family and gets Sol through the OpenAI subscription, using that provider's key and upstream
type. Neither key enters a sandbox: each is resolved at the proxy when the run is routed (ADR-0120).

### 2. Workflows declare diversity, never a vendor

A step (or a single-agent stage) may declare:

```yaml
model:
  tier: reasoning
  differFrom: [implement]          # stage names or stage/step refs whose runs' families this run must avoid
```

The engine passes the families **actually used** by the referenced runs (read from their `status.model`, see §3) to
the selector. A selector port, `modelselect.Selector`, is a pure function
`(tier, pool, avoid []family, spread) → candidate`. It picks the first candidate in pool order whose family is not in
`avoid`. When every candidate's family is avoided, which is the case when only one family is configured, it **falls
back** to the first candidate. It then records `diversity: unmet` with the reason, and the engine emits a
`ModelDiversityUnmet` Warning event. A missing second family never blocks an item.

The choice is made **once per run in the control plane** and written into the run job as the concrete resolved
binding. The model proxy routes the run's token to the chosen provider and model. The data plane still sees only
`tier:<tier>`, and the run token cannot switch models. The choice is stable across a restart because it is stored on
the run.

`factory-plan`, `pr-review` and the follow-up workflows set `differFrom` on code-review, verify, feedback-review and
the fan-out judge, pointing at the implementing stage. An item with only one family runs exactly as today, with a
warning.

### 3. Recorded

`AgentRun.status.model { provider, model, family, tier, diversity: met | unmet | unconstrained, reason? }`. The
observed transcript's model-call entries already carry the model; they now also carry the provider and family
(rule 14). The console shows a family chip on the run inspector, the stage card and the Now strip. An item's metrics
count runs per family.

### 4. Fan-out spreads branches across families (ADR-0170)

A `fanOut` step may declare `model: { tier, spread: families }`. Branches are assigned round-robin over the
**distinct** families in the pool, after removing the step's `differFrom` families when enough remain. With four
specialists and two families, each family gets two branches. With one family, every branch uses it, and the spread is
recorded as unmet. The judge is an ordinary step and declares `differFrom: [implement]`. Each `raisedBy` entry in the
merged report carries the branch's family, so agreement across families is visible.

### 5. Ports and registries

- `modelprovider.Resolver` is unchanged. A new `modelselect.Pool` builds the candidate pool from the resolved
  providers, and `modelselect.Selector` chooses from it. Both are wired in `cmd/`.
- The proxy's `Resolved` gains `Provider`. The upstream client is chosen per run by the provider's `type` through the
  existing upstream registry, so Anthropic and OpenAI-compatible upstreams coexist in one process.

## Consequences

- Review, verification and judging run on a different family whenever two families are configured. With Copilot, this
  needs a single provider whose tiers list two families.
- Rule 17 holds: workflows express a relation (`differFrom`, `spread`), and only `ModelProvider` names models.
- Cost and latency now depend on which family a run gets. Per-family metrics make this visible, and budgets remain a
  later seam.
- Cross-family is a quality heuristic, not a guarantee. An unmet constraint is a warning, never a block. A later policy
  (ADR-0180) may use `diversity: met` as a signal.
- New glossary terms: *model family*, *candidate pool*, *diversity constraint*, *family spread*.

```mermaid
flowchart LR
  MP1[ModelProvider anthropic] --> P[Candidate pool per tier]
  MP2[ModelProvider openai] --> P
  MP3[ModelProvider github-copilot] --> P
  P --> S{Selector<br/>avoid families of differFrom runs}
  S -- met --> R[AgentRun.status.model]
  S -- only one family --> W[fallback + Warning] --> R
  R --> X[Proxy routes run token to provider and model]
```

## Implementation notes (MM1)

- **One model per run.** The control plane chooses once, before the run starts (`AgentRun.status.model`), and the proxy
  routes the run's token to it whatever a request names; a request naming another tier or model is recorded as
  `requestedDiffers` in the observed entry, never honoured. Subagents of the run share its chosen model regardless of
  their own tier.
- A run with no tier (an agent pinned by `agentModels`, ADR-0028) has no `status.model`, so a later `differFrom` cannot
  avoid its family. A tier with no usable pool emits a `ModelPoolUnavailable` Warning and the proxy resolves the tier.
- The pool orders providers by name, then defaults first, explicitly (spread determinism).
- Deviations and deferrals are listed in ADR-0188's implementation notes: branch-tier refusal with `spread` in the
  compiler and `validate.py` (CEL cost budget), not admission; the tier value's scoped open schema; `differFrom` on
  steps only; no console family chip or per-family metrics; one HTTP upstream (no per-type upstream registry yet).
- `differFrom` families are read by listing the namespace's AgentRuns and filtering by item: runs carry no work-item
  label to select on.
