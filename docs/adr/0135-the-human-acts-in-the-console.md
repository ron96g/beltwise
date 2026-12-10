# ADR-0135: The human acts in the console — decide a gate, answer a clarification

- **Status:** Accepted
- **Date:** 2026-11-30
- **Supersedes (in part):** ADR-0105 §1/§2 — "the console never decides" (the console stays read-only for everything
  else); ADR-0133 §2's "the console never decides a gate" framing of the write routes
- **Extends:** ADR-0101 (gates), ADR-0117 §5 (criteria and role-based approvers), ADR-0123 (inline feedback), ADR-0133
  (live updates, restart)
- **Inherited from:** v1's item page (`../software-factory/web/src/app/items/[name]/page.tsx`: the gate panel with the
  artifacts under review, approvers, criteria and approve/reject with a reason)

## Context

An item waiting at a human gate (e.g. `pr-review`'s `review-verdict`, live: `controlplane-pull-requests-883`, Approval
`…-review-verdict-r2`) shows "waiting for a human decision", but the console gives the human no idea what to review
and no way to act: the UI API has no decide route by design (ADR-0105), so the only way to decide was `kubectl edit`.
Rule 8 says AI proposes and **humans approve** — the console is where the human is.

## Decision

### 1. "Action required"

When an item has an open (live, undecided) Approval or an open Clarification at its current stage, the item detail
opens with an **Action required** panel. For an Approval it shows the gate's stage and type, the approver roles, the
**criteria** as a checklist, **what to review** — the newest live artifact of each type the gate covers, inline as
Markdown, linking to the run inspector and the stage drawer — and **what approve / reject do** (the routes the
engine's compiler resolves). The UI API's `GateSummary` gains `onApprove`, `onReject` and `reviews`: a gate covers its
own stage's inputs/outputs, else the outputs of the stage before it (a review gate after the work it reviews). For a
Clarification it shows the questions and an answer form. The items list flags such items (**Action required**) and the
header counts the items that **need you** (re-read on a live change, never polled).

### 2. Decide routes on the UI listener only

- `POST /api/v1/approvals/{name}/decision` — `{decision: "approve"|"reject", reason?, criteria?: [checked]}`
- `POST /api/v1/clarifications/{name}/answers` — `{answers: [...]}`

They sit behind narrow ports, `Decider` and `Answerer` (ISP), implemented by `internal/decide.Gates` and wired in
`cmd/main.go`. They write **spec only** — the human-written fields (`decision`, `comment`, `decidedBy`, the new
`checkedCriteria`; `answers`, `answeredBy`) — with optimistic concurrency, and the engine routes on them as it always
has. Refusals: 404 unknown; 400 invalid (unknown decision, a reject without a reason, a criterion not on the gate, a
wrong number of / an empty answer); 409 superseded, already decided/answered, or not the item's open gate (the item is
not waiting at that stage); 405 non-POST; 503 without the port. They exist **only** on the UI listener, never the
runtime-facing services listener (SEC-15/16): the data plane still has no path to a decision (rule 19). The Next
proxy's POST allow-list gains exactly these two path shapes. A confirm dialog precedes every decision; the live update
(ADR-0133 §4) then moves the view.

### 3. A reject reason reaches the agents that redo the work

The workflow promises "the reason and inline notes reach the reviewer". Inline feedback already reaches the next run of
the producing stage/step (ADR-0123). The reject reason now does too: the AgentRun controller delivers, as one
`gate-decision` input file, the reason of every gate of the item whose **latest live decision is a reject** (a gate
approved later stops being delivered; a superseded approval is history). So after `review-verdict` is rejected, the
`analyze` re-run — researcher, explainer and reviewer — reads why, and stops reading it once the gate is approved.

### 4. Auth-ready, not authenticated (rule 9)

The handler binds every action to a principal through one seam (`Handler.principal`). There is no auth yet, so it is
the fixed **`console (unauthenticated)`** principal, recorded on the resource. **Role-based approvers
(`approvers: [{role: tech-lead}]`) are not enforced** until auth exists; the console says so next to the approver roles.
A later auth layer replaces the seam and adds the role check in the `Decider`.

## Consequences

- A human can review and decide a gate, or answer an agent's questions, without `kubectl`.
- The console has write routes that decide; they remain spec-only, UI-listener-only, and refused on any gate that is
  not the item's open one, so a stale page can never decide a different state than it showed.
- Until auth lands, the console must not be exposed beyond trusted operators (SEC-15 still applies).

## Alternatives considered

- **Keep deciding in `kubectl`.** Rejected: it is the problem.
- **A `Decision` resource.** Rejected: the Approval already carries the human-written decision fields; a second kind
  would duplicate them.
- **Route the reject reason through a `Feedback` resource.** Rejected: feedback targets an artifact and one
  stage/step; a gate rejection is about the whole attempt and reaches every run that redoes it.
