# ADR-0221: Follow-up items from a review

- **Status:** Accepted
- **Date:** 2026-12-11
- **Builds on:** ADR-0168 (a work item's base), ADR-0157 (input producers), ADR-0191 §5 (the findings registry keyed by
  ArtifactType), ADR-0130 (New item), ADR-0039 (v1 follow-up items — taken here in a lean v2 form)

## Context

A `pr-review` item ends with a review the factory posted on someone's pull request. Often the reviewer (or the author)
wants the factory to *do* the follow-up work: fix the findings, on top of that pull request. v1 (ADR-0039) modelled
follow-ups with copied context and parent/child bookkeeping. ADR-0168 now lets any item start from a pull request and
read its discussion (`base-context`), so most of the follow-up is already there; what is missing is the link back to the
review and the review's findings as input.

## Decision

### 1. A follow-up is an independent item with provenance

From an item that reviewed a change request, a human clicks **Create follow-up** in the console. The control plane
creates a new **manual** WorkItem (workflow `factory-plan` when offered, or the one the human picks) with:

- `spec.base {repository: <origin's first repository>, kind: pullRequest, pullRequest: <origin's externalRef>}` —
  resolved and pinned exactly as ADR-0168 (an unusable base refuses the creation; nothing is created);
- `spec.origin {workItemRef}` — typed, **immutable** (CEL), provenance only;
- the label `factory.ai-dlc.io/origin-uid: <origin UID>`, so the console lists an item's follow-ups (a UID, not a name,
  so a recreated namesake is never mistaken for the origin).

No `ownerReference` (deleting the review must not delete the follow-up), no copied status, approvals, source identity
(`sourceRef` is `manual`, no `externalRef`) or write-back to the origin's source. The follow-up publishes its own pull
request (ADR-0161); stacking it on the base (ADR-0168 §4) is B1b.

### 2. The review's findings are an input, never a snapshot copy

A registered input producer **`origin-review`** (ADR-0157) delivers the origin item's **newest live review report** —
the newest live artifact whose type is registered in the findings registry (`pr-review-report`, `code-review-report`;
ArtifactType-keyed, no switch on workflow names) — as `{origin, originTitle, artifactType, artifact, report}`, recorded
once per round as the follow-up's own artifact. An item without an origin gets nothing and **no missing-input noise**;
an origin without a live review report records nothing and the input is reported missing (never fabricated). The base
change request's discussion arrives through `base-context` (ADR-0168 §3).

### 3. One route, the server derives everything

`POST /api/v1/workitems/{name}/follow-ups` (UI listener only, SEC-15/16; spec-only, rule 5) behind a narrow
`FollowUpCreator` port, with an optional body `{title, description, workflowRef}`. The proxy allow-list is extended by
exactly that path. A dedicated route was chosen over `POST /workitems` with `origin` because the base, the repository
and the origin UID must come from the origin item as the control plane reads it, never from the browser: the client
cannot claim an arbitrary origin or base. Refusals: unknown origin 404; an origin that reviewed no change request on a
repository 400; an unusable base 400 with the forge's reason; non-POST 405; unwired 503.

### 4. Console

The item header offers **Create follow-up** on an item that names a change request and a repository (the server still
validates), shows **Follow-up of <origin>** on a follow-up, and lists an item's **Follow-ups** (the UI API's
`followUps[]` and the item summary's `origin`).

## Consequences

- A review's findings become actionable work in one click, reusing the base machinery; nothing of the review's
  lifecycle leaks into the follow-up.
- `factory-plan` (in the manifests repository) declares `origin-review` and `base-context` on its agent stages and
  defines the two ArtifactTypes — out of this repository's scope (ADR-0195).
- v1's richer follow-up semantics (automatic creation, parent status roll-up) are intentionally not carried forward.

## Amendment (2026-12-11): what counts as a reviewed change request

Architecture review found two gaps in §1/§3, fixed before acceptance:

1. **Change request by Source type, not id shape.** An item counts as having reviewed a change request only when its
   Source's type is registered as a change-request source (`Registry.RegisterChangeRequestSource`, today `github-pr` and
   `gitlab-mr`). A numeric `externalRef.id` is not enough: issue numbers are numeric too, and on GitLab an issue number
   can name an unrelated merge request. Any other origin is refused with 400.
2. **The repository matches the Source.** The follow-up's base repository is the one of the origin's repositories whose
   host target (ADR-0163 repository host registry) is the Source's `connection.repo` — not the first listed. No match or
   several matches are refused with 400 (ambiguous).

Both decisions sit behind the console's narrow `ChangeRequestOrigins` port (`source.ChangeRequestOrigins`). Also:
`spec.origin.workItemRef` refuses a namespace (CEL); a create that sends both `revision` and `base` is a 400; the
default workflow is the `--follow-up-workflow` flag (default `factory-plan`).
