# ADR-0182: Agent-assessed approval for planning gates

- **Status:** Proposed (design; to be implemented as item A2)
- **Date:** 2026-12-03
- **Amends:** ADR-0180 §2 (signal authority), rule 8
- **Builds on:** ADR-0180 (approval policies), ADR-0181 (model family diversity), ADR-0113 (typed artifacts),
  ADR-0149 (decision ledger), rules 14, 17, 19

## Context

ADR-0180 lets a policy approve a human gate only on signals the control plane computes: `changed-paths`, `diff-size`
and `checks`. All three judge the candidate commit. Planning gates (`spec-review`, plan approval,
`verification-plan-review`) are reached before any code exists, so those signals are `unknown` there and every planning
gate goes to a human. The signals that do exist at planning time (`open-decisions`, `manual-obligations`, `unit-count`,
`review-verdict`) come from agent-written artifacts and are `RestrictiveOnly`: they can never approve.

The factory therefore cannot run low-impact work without a human, even when the plan is trivially safe. The goal is to
let an **independent agent's assessment** approve a planning gate, without weakening the safety of code reaching a
pull request.

## Decision

### 1. A third authority: `Assessed`, valid only on planning gates

Signals gain a third authority beside `ControlPlane` and `RestrictiveOnly`:

- **`Assessed`**: a signal derived from an independent assessment (§2). It counts as an approving rule **only** when:
  - the policy declares `trust: agent-assessment`, **and**
  - the gate is a **planning gate**, meaning its Approval has no candidate commit. The gate type is registered as such
    in the gate registry (`gate.Planning`), never matched by name.

On any other gate, an `Assessed` rule behaves as `RestrictiveOnly`. **The ship gate and every code-bearing gate still
need a passing `ControlPlane` rule (ADR-0180).** A wrong plan approval costs rework; it never lets unreviewed code reach
a pull request.

### 2. An independent impact assessment

When an Approval on a planning gate references a policy with `trust: agent-assessment`, the engine runs one
**assessment** `AgentRun` for it. The run uses the `impact-assessor` agent with the `impact-assessment` skill, and
publishes a schema-typed `impact-assessment` artifact:

```json
{
  "complexity": "trivial | low | medium | high",
  "openQuestions": [{ "question": "...", "blocking": true }],
  "riskAreas": ["security", "data", "infra", "api-contract", "performance", "ux", "none"],
  "plannedPaths": ["docs/**"],
  "affectedComponents": ["..."],
  "confidence": 0.0,
  "rationale": "..."
}
```

The assessment is constrained in four ways:

- **Independent of the planner.** The assessor is a different agent from the producing stage's agents. It runs with
  `model.differFrom` the producing stage (ADR-0181), so it uses another model family when one is configured. When none
  is, the result is recorded as `diversity: unmet`, and the policy may require `diversity: met`.
- **Read-only.** The assessor gets the gate's covered artifacts, the signal and the decision ledger as inputs. It has no
  write tools except `publish_artifact` for its own output, and no shell.
- **Bound to the Approval.** The assessment is recorded against the Approval, using its name and round. A stale or
  foreign assessment is `unknown`.
- **No verdict of its own.** The assessment carries no "approve" field. Only the factory decides, by applying the
  policy's thresholds.

### 3. Assessed signals with thresholds set by the factory

| Signal | Passes when |
|---|---|
| `assessed-complexity` | `complexity` ≤ the policy's `max` |
| `assessed-open-questions` | no question with `blocking: true`, and at most `maxOpen` questions in total |
| `assessed-risk` | `riskAreas` ∩ the policy's `deny` = ∅ |
| `assessed-paths` | every `plannedPaths` glob is within the policy's `allow` and none is within its `deny`, with the same semantics as `changed-paths` |
| `assessed-confidence` | `confidence` ≥ `min` |
| `assessor-diversity` | the assessment run's `status.model.diversity == met` |

An `Assessed` rule approves only when the policy's rules **all** pass. That includes the existing `RestrictiveOnly`
vetoes, which apply to the agent-written plan:

- `open-decisions`: no open required decision;
- `unit-count`: at most N Units;
- `manual-obligations`: none.

At the ship gate, the real `changed-paths` rule later checks the paths the assessor *predicted* against the code that
was actually changed. A mismatch beyond the policy is a human gate. The console marks this as **"plan scope exceeded"**
and records it on the item, so a lying or mistaken plan is caught where it is checkable.

```yaml
apiVersion: factory.ai-dlc.io/v1alpha1
kind: ApprovalPolicy
metadata: { name: low-impact-planning }
spec:
  mode: dry-run
  trust: agent-assessment
  selector: { gateTypes: [human-approval, verification-plan-review], stages: [spec-review, plan-review] }
  rules:
    - { signal: assessed-complexity, max: low }
    - { signal: assessed-open-questions, maxOpen: 0 }
    - { signal: assessed-risk, deny: [security, data, infra, api-contract] }
    - { signal: assessed-paths, allow: ["docs/**", "**/*.md"], deny: ["terraform/**", "**/*.tf"] }
    - { signal: assessed-confidence, min: 0.8 }
    - { signal: assessor-diversity }
    - { signal: open-decisions }
    - { signal: unit-count, max: 2 }
```

### 4. Calibration: earn trust with numbers

- **Measure agreement in dry-run.** In `dry-run`, each evaluation records `wouldApprove` next to the human's actual
  decision. The UI API and the console report, per policy, the **agreement rate**. Agreement means auto-approve where the
  human approved, and stay with a human where the human rejected. The rate is computed over the last N decided
  Approvals.
- **Warn before enforcing early.** Admission warns when a `trust: agent-assessment` policy is switched to `enforce`.
  Whether enough dry-run history exists to justify it is a human call, documented in the ADR; it is a warning, never a
  refusal.
- **Spot checks.** `spec.audit.sampleRate` (default `0.1` for `trust: agent-assessment`) sends a random share of the
  gates that *would* auto-approve to a human anyway. The sample is deterministic per Approval name. The human's decision
  feeds the agreement rate.

### 5. Recording, and what does not change

- `Approval.status.policy` records the assessment artifact's name, the assessor's model family and each signal's
  result. `decidedBy` is `policy:<name>`, and the console labels the decision **"approved by agent assessment"**.
- Admission warns on every `trust: agent-assessment` policy, in addition to ADR-0180's warnings.
- The other ADR-0180 guarantees hold. Policies never reject, and Clarifications are never answered. The ship gate and
  every gate with a candidate commit still need a passing `ControlPlane` rule.

Rule 8 becomes: never bypass a `human-approval` gate without an ADR or an `ApprovalPolicy` that the gate references.
Code-bearing gates require deterministic control-plane signals. Planning gates may also be approved by an independent,
calibrated agent assessment (ADR-0182), and never by the producing agent's say-so.

## Consequences

- Low-impact work can run without a human. The plan is approved by an independent assessment, and the code is approved
  by control-plane signals at ship.
- The added risk is limited to planning, where a wrong decision costs rework. The ship gate checks the predicted plan
  scope against the real diff.
- Each assessment costs one extra run per planning gate, ideally on the cheaper `fast` or `reasoning` tier that the
  policy selects.
- This depends on ADR-0181 for the diversity guarantee. Without it, `assessor-diversity` cannot pass, and policies that
  require it stay with a human.
- New glossary terms: *impact assessment*, *assessed signal*, *planning gate*, *agreement rate*, *spot check*.

```mermaid
flowchart TD
  G[Planning gate reached] --> A[Approval created]
  A --> T{policy trust: agent-assessment?}
  T -- no --> H[ADR-0180: no candidate, human]
  T -- yes --> R[Assessment run: impact-assessor, differFrom producer]
  R --> S[Assessed + restrictive signals, factory thresholds]
  S -- all pass, not sampled, enforce --> AP[Approved: policy name, agent assessment]
  S -- fail, unknown, sampled or dry-run --> H2[Human decides; agreement recorded]
  AP --> SH[Later at ship: changed-paths vs plannedPaths]
  SH -- within policy --> OK[ADR-0180 ControlPlane rules]
  SH -- plan scope exceeded --> H3[Human]
```
