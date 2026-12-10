# ADR-0193: Agent blame — line-level attribution of factory code

- **Status:** Proposed (item G1)
- **Date:** 2026-12-05
- **Builds on:** ADR-0122/0127 (writable checkout, export, candidate chain), ADR-0153 (`status.change`), ADR-0161
  (one PR per item, `BranchPusher`), ADR-0163 (forge neutrality), ADR-0166 (`pr-description`), ADR-0179 (monotonic
  candidate), ADR-0181 (`status.model`), ADR-0190 (item tabs), rules 5, 7, 14, 16, 18, 19, 24
- **External standard:** [Git AI Standard v3.0.0](https://github.com/git-ai-project/git-ai/blob/main/specs/git_ai_standard_v3.0.0.md)
  (`refs/notes/ai`, `authorship/3.0.0`)

## Context

A reviewer of a factory pull request, and later a maintainer of the merged code, wants to know for any line **which
agent wrote it, in which step, with which model, and why** — and how much of a change is the factory's versus a
human's. [git-ai](https://github.com/git-ai-project/git-ai) solves this for local agents: agents report the lines they
wrote ("checkpoints"), and the attribution is stored as Git Notes in an open format that `git ai blame` and editor
plugins read.

The factory does not need agents to self-report. Every code-producing `AgentRun` already exports its change as a commit
on top of a known `status.baseCommit` (ADR-0122/0127), the control plane ingests it (`status.exportRef`), the candidate
only moves forward (ADR-0179), and the run records its agent, step, Unit and model (ADR-0181). The attribution is
therefore **derivable by the control plane from its own records** — deterministic, and independent of anything the data
plane claims (rule 19).

## Decision

1. **Attribution is computed, never reported.** A pure `attribution` package derives, for a commit range
   `base..head` in the mirror, which lines each factory commit introduced: for each run export commit `E` with parent
   `P = status.baseCommit`, the lines *added* in `P..E` belong to that run. The commit → run mapping comes only from
   the item's live AgentRuns (`status.exportRef`); a commit with no run (a human push to `factory/<item>`, the pinned
   base) is **untracked** — the git-ai meaning of "provenance unknown", treated as human. Git is read as data only,
   with the ingest's isolated configuration (rule 18: no workload git config, hooks or filters). The runtime never
   contributes to it.
2. **Granularity: run + step.** One attribution **session** per `AgentRun`. A line resolves to the run, and through
   it to item, stage, step, Unit, attempt, agent, model, family and tier, and to the run's observed transcript in the
   console. Tool-call granularity is a later seam (it needs edit mapping inside the sandbox).
3. **Stored as Git Notes in the git-ai v3 format.** For every factory commit pushed to `factory/<item>`, the
   control plane writes one `authorship/3.0.0` note under `refs/notes/ai`:
   - attestation: per file, `s_<id>::t_<id> <ranges>` for the lines that commit added (line numbers at that commit);
   - session id `s_` + `SHA256("opencode:<namespace>/<run>")[0..14]`, trace id `t_` + `SHA256("<namespace>/<run>/<step>")[0..14]`
     (deterministic and unique per run, so recomputation is idempotent);
   - `sessions[s_…].agent_id = {tool: "opencode", id: "<namespace>/<run>", model}`, and `custom_attributes` with
     `factory.item`, `stage`, `step`, `unit`, `attempt`, `agent`, `family`, `tier` (strings, no prompt text);
   - no `prompts` content, no `messages_url`, no human records (unattributed = human); `base_commit_sha` = the parent.
   Notes never contain prompts, transcripts or secrets (rule 16); the transcript stays in the factory.
4. **Pushed through the outbox, never forced.** The `pullRequest` effect, after `BranchPusher` pushes the branch,
   enqueues an `attributionNotes` effect (rule 7) whose handler fetches the remote `refs/notes/ai`, adds notes **only
   for factory commits that have none** (never overwrites a note, so a git-ai user's own notes survive), and pushes the
   notes ref fast-forward; a rejection re-fetches and retries; a permanent refusal is a visible publication failure that
   does not block the item. The push goes through a neutral `NotesPusher` port registered per repository host type
   (rule 24). `Repository.spec.attribution.notes` (`push` default, `off`) lets a repository opt out.
5. **The factory's own record.** The derived attribution of the item's candidate is also exposed read-only on the UI
   API (`GET /api/v1/workitems/{name}/blame?path=` per file, and `attribution` totals on the item detail): computed on
   demand from the mirror and the runs, cached by candidate commit, bounded. It is not a new kind — it is a projection
   of existing records, recomputable at any time.
6. **Surfaces (MVP).**
   - **PR body:** the `pullRequest` body gains an "Authorship" line — factory vs untracked added lines and the split by
     agent/step and model family (counts only), computed by factory code, not by the release-manager agent.
   - **Console blame view:** on the Implementation & checks tab, a file list of the candidate's changed files and a
     per-line gutter coloured by run, each line linking to its run in the run inspector; untracked lines shown as human.
7. **Not in scope (seams).** Re-mapping notes after a squash/rebase merge on the forge (the M37 watcher sees the merge;
   a later item re-attributes onto the merge commit per the standard's §2); tool-call trace ids; MCP/Rivet blame tool
   (X1); token cost per line; human author records (`h_` keys).

```mermaid
sequenceDiagram
    participant R as AgentRun controller
    participant M as Mirror
    participant A as attribution (pure)
    participant O as Outbox
    participant F as Forge
    R->>M: ingest export (exportRef, baseCommit)
    Note over R: pullRequest effect pushes factory/<item>
    R->>O: enqueue attributionNotes(item, head)
    O->>A: derive base..head from runs + mirror
    A-->>O: authorship/3.0.0 note per factory commit
    O->>F: fetch refs/notes/ai, add missing notes, push (no force)
```

## Consequences

- Factory code is blameable with standard tools (`git log --show-notes=ai`, `git ai blame`, git-ai editor plugins)
  without installing anything in the sandbox or trusting the agent.
- Attribution is exact for factory commits and conservative elsewhere: a human edit on the branch makes its lines
  untracked; a later run that rewrites a line takes it over (last writer wins, as in the standard).
- A squash-merge on the forge loses notes on the merged commit until the merge re-mapping seam is built; the per-PR
  numbers stay in the PR body.
- New outbound effect and a pushed ref on customer repositories, governed per repository.

## Open questions

- Confirm the pushed `factory/<item>` history keeps one commit per run export (no squash on push); otherwise notes are
  computed on the pushed commits by blaming against the run chain.
- GitLab notes push (F2 host) — same port, verify protected-ref behaviour for `refs/notes/*`.
