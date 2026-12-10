# ADR-0180: Approval policies auto-approve low-impact human gates

- **Status:** Accepted (implemented as item A1)
- **Date:** 2026-12-03
- **Amends:** rule 8 (human in the loop), ADR-0135 (the human decides in the console)
- **Builds on:** ADR-0113 (artifacts), ADR-0116 (definition CRDs), ADR-0153 (change summaries), ADR-0155 (scoped
  checks: path classification, fail closed), ADR-0163 (forge neutrality), rules 4, 5, 14, 17, 19, 22

## Context

Every `human-approval` gate (and the human-decided gate types: `verification-plan-review`,
`verification-candidate-review`, `ticket-publication`, `retrospective-review`) stops the item until a person decides.
For low-impact changes, such as docs only, a typo or a dependency bump without a lockfile drift, this stop costs hours
and adds no safety. High-impact changes, such as edits to a core library or Terraform, must still stop. The goal is
that, in principle, the factory can take a change from intent to a published pull request with no human. This happens
only when an explicit, reviewable **policy** says the change is safe to approve without a person.

Rule 8 forbids bypassing a human gate without an ADR, and rule 19 says the data plane has no authority. This ADR is
that decision. It is shaped so that **no agent output can approve anything**.

## Decision

### 1. `ApprovalPolicy` is a definition CRD

`ApprovalPolicy` (group `factory.ai-dlc.io`) is a fully typed definition CRD. It is authored in Git, applied as a CR and
resolved from the API server. There is no file loader (rule 22).

```yaml
apiVersion: factory.ai-dlc.io/v1alpha1
kind: ApprovalPolicy
metadata: { name: docs-only }
spec:
  mode: enforce              # enforce | dry-run
  selector:                  # which gates it may apply to
    gateTypes: [human-approval, verification-candidate-review]
    workflows: [factory-plan, pr-review]     # optional; empty = any
    stages: [ship, review]                   # optional
    repositories: [software-factory-v2]      # optional
  rules:                     # ALL must pass (AND); first failing rule is the reason
    - signal: changed-paths
      allow: ["docs/**", "**/*.md"]          # every changed path must match
      deny:  ["terraform/**", "libs/core/**", "**/*.tf"]  # any match → human
    - signal: diff-size
      maxLinesChanged: 200
      maxFiles: 20
    - signal: checks
      require: passed                        # all readiness/verified checks passed at the candidate
    - signal: review-verdict
      allow: [approve]                       # the agent's review may only make it stricter
```

A gate opts in with `gate.policyRefs: [docs-only, deps-bump]`. Without `policyRefs`, the gate behaves exactly as it
does today. A `Repository` may set `spec.approvalPolicyRefs` to **narrow** the gate's policies, never to widen them:
the effective set is the intersection. That keeps a repository from opting itself into auto-approval.

### 2. Signals come from a registry, evaluated deterministically by the control plane

Each rule names a **signal** that is resolved through a registry (rule 4). A signal is a pure function of the control
plane's own recorded data: the pinned base, the candidate commit, CheckRuns, artifacts and the decision ledger. It
returns `pass`, `fail(reason)` or `unknown`. **`unknown` and errors count as `fail`**, the same fail-closed rule as
ADR-0155.

| Signal | Source of truth | Gates it suits |
|---|---|---|
| `changed-paths` | `git diff --name-only base..candidate` in the control plane (as data; ADR-0153) | ship, PR review, verification |
| `diff-size` | `--numstat` (ADR-0153) | ship, PR review |
| `checks` | the item's newest-attempt CheckRuns at the candidate (`loop.NewestAttempts`) | ship, verification |
| `review-verdict` | a typed review artifact's verdict field (schema-validated) | PR review, code review |
| `verification-outcome` | `verification-report.outcome == pass` and no `manual-review-pending` | verification-candidate-review |
| `open-decisions` | the plan's decision sheet against the decision ledger: no open required decision (restrictive only) | plan gates |
| `manual-obligations` | the `units-of-work` manifest: no manual obligation | plan, ship |
| `unit-count` | the manifest's Units ≤ N | plan gates |

An agent-produced artifact (including the plan's decision sheet behind `open-decisions`) can feed a signal only
through a **schema-typed field**, and only to make the result stricter. The `allow` list says which values may pass, so a model that writes "approve" does not approve anything. The
deciding inputs are paths, sizes and check results, which the control plane computes itself. `checks` and the path
signals judge an **agent-authored commit**: the candidate may edit its own build, test and CI definitions, so a policy
using `checks` must also have a `changed-paths` rule that denies them (refused by `validate.py`, warned at admission).
`checks` at a gate without a candidate commit (a plan gate) is a final unknown. A gate type whose stage
has no applicable signal for a rule fails that rule. Such a gate therefore **always goes to a human**.

### 3. Evaluation and recording

When an approval-behaviour gate is reached, the engine **always creates the `Approval` CR** as it does now. The
Approval controller then evaluates the effective policies in name order. The first policy whose rules all pass
decides the result:

- **enforce:** the controller writes the decision `approved` with `decidedBy: policy:<name>` and
  `status.policy { name, generation, mode, signals[{name, result, reason}] }`. The item resumes through the gate's
  `onApprove` route. A `PolicyApproved` event is emitted.
- **dry-run:** the controller records the same `status.policy` with `wouldApprove: true` and leaves the Approval open
  for a human. The console shows "policy *docs-only* would have approved". Dry-run lets a policy be calibrated before
  it is trusted.
- **no policy passes:** the Approval stays open with every policy's failing reason. The console shows *why* a human is
  needed, for example "terraform/main.tf matches deny of *docs-only*".

Evaluation runs once per Approval, against its candidate commit. A new candidate means a new round and a new Approval.
A policy edit is never applied retroactively. Policies never **reject**: a gate the policy cannot approve goes to a
human. Everything is recorded (rule 14). The draft PR body and the reviewer checklist state that the gate was
auto-approved, by which policy, and with which signals.

### 4. Boundaries that do not move

- Auto-approval is an ordinary, final Approval decision: the decide route keeps answering 409 on a decided
  Approval. A human who disagrees restarts the item from the stage (M24: a new round with a new Approval, evaluated fresh;
  the decided auto-approval stays as a record, as a human's decision does) or rejects at a later gate.
- `Clarification`s, meaning questions to a human, are not gates and are never auto-answered.
- The data plane gains no authority. Policies are evaluated in the control plane, from the control plane's records.
- Publishing stays draft and opened only, through the outbox. The factory never merges.
- Ports: `approvalpolicy.Resolver` (definition), `approvalpolicy.Signal` (one per registered signal) and
  `approvalpolicy.Evaluator` (pure: policy + gate context → result). The Approval controller depends on the
  `Evaluator` only, and wiring happens in `cmd/`.

### 5. Implementation notes (A1)

- The "covers every human gate" warning is a **ValidatingAdmissionPolicy** in `Warn` mode
  (`controlplane/config/admission/`), the platform primitive, rather than a webhook server.
- The engine records the gate context on the Approval it creates (`spec.gateType`, `workflow`, `repositories`,
  `commit`, and the effective `policyRefs`), so a later workflow or repository edit never changes an existing
  Approval's policies. A repository that cannot be resolved narrows to no policy.
- `changed-paths` and `diff-size` read the first repository's pinned base..candidate numstat; an item with several
  repositories, a truncated path list or a missing candidate is `unknown` (fail closed).
- **Signal authority.** Each signal is registered with an authority: `ControlPlane` (`changed-paths`, `diff-size`,
  `checks` — computed by the control plane) or `RestrictiveOnly` (`review-verdict`, `verification-outcome`,
  `open-decisions`, `manual-obligations`, `unit-count` — they read what an agent wrote; `open-decisions` takes the
  required decisions from the agent-written plan, so an omitted decision would pass it). A
  policy passes only when at least one `ControlPlane` rule passed, so no agent output can approve; admission warns and
  `validate.py` refuses a policy without such a rule.
- `review-verdict` and `verification-outcome` read only artifacts produced by a run of the Approval's candidate commit
  (`AgentRun.status` check commit); anything else is `unknown`.
- A `checks` rule that is unknown only because a check of the candidate still runs — or none ran yet while the
  item's repositories declare checks — is **pending** (recorded as `status.policyWaiting`, shown in the console): when no rule failed
  definitely, the controller re-evaluates later and decides once the checks are terminal. A definite fail is final.
- **Rule-5 exception.** `spec.decision`/`decidedBy` are written by humans, and by the Approval controller only for an
  enforcing policy's approval (`policy:<name>`); the engine-written gate context on the Approval is immutable
  (`self == oldSelf`). Policies resolve in the Approval's namespace.

## Consequences

- With a broad enough policy on every human gate, an item can run end to end without a person. That is an explicit
  choice authored in Git and visible on every Approval, never a default.
- A badly written allow-list is the main risk. Deny lists win over allow lists, unknown fails closed, and dry-run
  exists to calibrate first.
- Rule 8 is amended to: "Never bypass a human-approval gate without an ADR **or an `ApprovalPolicy` that the gate
  references** (ADR-0180)."
- A policy whose selector covers **every** human-decided gate type (or has an empty `gateTypes`) is accepted, but
  admission (a `ValidatingAdmissionPolicy` in Warn mode) returns a **warning** and the console marks it "covers every human gate": removing humans
  entirely is allowed, never silent.
- New glossary terms: *approval policy*, *policy signal*, *auto-approval*, *dry-run policy*.

```mermaid
flowchart TD
  G[Gate reached] --> A[Approval created]
  A --> P{policyRefs?}
  P -- none --> H[Wait for human]
  P -- yes --> E[Evaluate policies<br/>deterministic signals]
  E -- all rules pass, enforce --> AA[Approved by policy:name<br/>recorded + event]
  E -- all rules pass, dry-run --> DR[Record wouldApprove] --> H
  E -- any rule fails/unknown --> R[Record reasons] --> H
  AA --> N[onApprove route]
  H --> N
```
