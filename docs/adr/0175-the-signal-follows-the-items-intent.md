# ADR-0175: The signal follows the item's intent — a new version when the source changes

- **Status:** Accepted (design; implemented as item C27)
- **Date:** 2026-12-02
- **Amends:** ADR-0121 §1 ("created once and never rewritten"), ADR-0113 §1 (the superseded label is reversible metadata; content never changes)
- **Builds on:** ADR-0113 (artifacts are immutable), ADR-0141 (refresh, upstream state, re-review at latest),
  ADR-0133 (restart), ADR-0158 (`pr-context`), rules 5, 6, 14, 20

## Context

Every work item has a `signal` artifact, its intent rendered as Markdown (title, description, context, source). The
WorkItem controller creates it once, under the fixed name `<item>-signal`, and never rewrites it (ADR-0121 §1), because
artifacts are immutable (ADR-0113).

A sync or a refresh (ADR-0141) updates the item's `spec.title` and `spec.description` when the source changes, so the
item and its signal drift apart. Agents only read the signal, so every later run works from the **first** text it ever
saw. Live: `controlplane-pull-requests-887` reviewed a pull request whose description had been rewritten two days
earlier; every review round read the original description. For a pull request review the description is part of what
is reviewed, so the review was wrong in a way no human could see in the console.

## Decision

### 1. A new signal version when the intent changes

The signal stays immutable; the item gets a **new version** when its rendered intent changes:

- the controller renders the signal content from the current spec (`signalContent`, unchanged);
- when no signal exists, or the **newest live** signal's content differs, it creates a new `signal` artifact;
- versions are named deterministically by content: the first keeps `<item>-signal` (existing items keep theirs),
  later ones are `<item>-signal-<hash>` (a short hash of the content), so a repeated reconcile never creates a
  duplicate and a change back to an earlier text reuses that version;
- each version records the item `metadata.generation` it was rendered from (annotation) so "newest" is well defined
  and never inferred from a timestamp. The annotation marks the generation a version was rendered from; it is not refreshed while the content
  is unchanged (only a version made live again by a change back records the current generation).

Any spec change counts — a sync, a refresh, re-review at latest, or a human editing the item.

### 2. Runs read the newest signal

Input resolution delivers the **newest live** signal version to a run that declares `signal`, like any other input
with several versions. Older versions stay as history (rule 14), are shown in the console as earlier versions, and are
never delivered.

### 3. A change does not restart anything by itself

A running run keeps the signal it was given. A changed signal does not move or restart the item — re-review at latest
(ADR-0141) and Restart (ADR-0133) stay the deliberate human actions; the next run that reads `signal` gets the new
version. The console marks a stage whose runs read an older signal version than the newest ("intent changed since this
ran") so the human can decide to restart; that marker is derived, never stored.

### 4. Repair of existing items

No migration: an item whose `<item>-signal` is stale gets a new version on its next reconcile after C27 ships, and the
stale one becomes history. Deleting a signal by hand (the stop-gap used for 887) is no longer needed.

## Implementation notes (C27)

- "Newest" is the one **live** version: when a new version becomes live, the others get the existing superseded
  label (the new one is made live first, so a reader never sees none); a change back to an earlier text makes that
  version live again by relabelling. Only labels and the generation annotation change — never content. Input
  resolution therefore needs no new rule: it already skips superseded artifacts.
- What a run read is recorded once at start in `AgentRun.status.inputArtifacts`; the console's "intent changed since
  this ran" marker is derived from it. Runs started before C27 have no record and are never marked.
- §2's "shown in the console as earlier versions" is partial: the UI API lists `signalVersions` by name; no view
  shows their content yet.

## Consequences

- Agents always work from the item's current intent; the review of a rewritten pull request reviews what it now says.
- An artifact is still never rewritten; the intent's history is visible.
- Cost: one more input-resolution rule (newest version) and a derived console marker.
- Accepted risk: a run that started before a change finishes with the old intent; the marker makes that visible.
