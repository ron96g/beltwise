# ADR-0191: Discuss a work item with a live agent

- **Status:** Accepted (implemented as item M40); diagrams in replies validated and repaired by ADR-0208
- **Date:** 2026-12-04
- **Builds on:** ADR-0080/0099 (two planes, sandbox), ADR-0118/0119 (OpenCode host, MCP tool surface), ADR-0136
  (finding paths), ADR-0142 (Rivet, confirm cards, part renderers), ADR-0144 (Explainer), ADR-0148 (proposal cards),
  ADR-0170 (`raisedBy`), ADR-0190 (item tabs), rules 5, 8, 14, 16–19

## Context

A reviewer reads a pull request on the forge beside the factory's `pr-review` item and wants to ask "why was it done
like that?", "is XYZ better?", or "check foo.go line 67" — and get an answer **in seconds**, backed by the code. The
M33 explainer (ADR-0144) answers from the record only (no code access); an `AgentRun` takes a sandbox start per
question. When the human agrees something belongs in the review, the factory — not the human — should write and post
it, so every review comment still passes the verdict gate and the outbox.

## Decision

1. **A warm discussion session.** Opening a discussion starts (or reuses) one **long-lived, read-only OpenCode host**
   for the item, inside the enforced bwrap sandbox (rule 18): the same entrypoint as a run (`dataplane/runner.ts`) in a
   **serve-turns mode** (`FACTORY_MODE=discuss`). The host materializes the discussion agent, its skill and the item's
   artifacts as inputs once, then reads turns as JSON lines on stdin and writes events (text deltas, tool calls, tool
   results, turn end) as JSON lines on stdout. Only the first open pays the start ("warming up"); later turns go to the
   running host.
   - **Code:** a fresh checkout of the item's code state — its candidate commit, else its pinned revision — mounted
     **read-only** at `/session`; only OpenCode's own directories (`.opencode`, `.opencode-state`, `.factory`) are
     writable binds over it. The agent gets `read`/`grep`/`glob` and the factory's MCP tools only; every write and
     shell tool is withheld (`readOnly`), and the session never exports.
   - **No network, no secret:** model access only through the proxy with a **discussion-scoped token**; factory tools
     through the stdio MCP shim (rule 16/17). The token's subject is namespace-scoped, `discussion/<namespace>/<name>`
     (rule 9) — never an AgentRun name — and is also the discussion's transcript key; the tool surface resolves the
     Discussion from it. Its TTL is the longer of the idle timeout and the turn bound, plus 5 minutes, and it **slides**:
     every turn renews the same token (start and end), so a busy discussion never loses access mid-turn; closing the
     session (idle, limit, shutdown) revokes it. A session answering a turn is never swept as idle.
   - **Lifecycle:** an in-process `discussion.Manager` behind the `discussion.Sessions` port (Open/Send/Close/State)
     over a `Launcher` port (bwrap adapter in `internal/backend`, a fake for tests). Idle timeout (`--discussion-idle`,
     default 15m) tears a session down; at most `--max-discussions` (default 4) run at once — an open beyond that is
     refused (429), never queued silently. Reopening after idle restarts the session. A control-plane restart loses the
     process; the Discussion reads `Idle` and the next turn restarts it.
2. **The record (rule 14).** `Discussion` is a namespaced runtime kind owned by the WorkItem, one per item
   (`<item>-discussion`, hashed when long). `spec` (written by the UI listener): `workItemRef`, `agentRef`, `commit`,
   `openedBy`, and the human's `decisions[]` on proposals (`{proposal, action: confirmed|discarded, by, artifact?}`).
   `spec.decisions` is **human intent**, written only by the UI listener's confirm/discard route (rule 5: humans write
   spec); the controller never writes it.
   `status` (written **only** by the Discussion controller, projected from the manager): `phase`
   (`Warming|Ready|Idle|Failed`), `startedAt`, `lastTurnAt`, `turns`, `message`. The manager wakes the controller
   through a channel source. Turns are in the transcript store under the Discussion's name: the runtime's events as
   **reported**, the proxy's model calls and the tool surface's calls as **observed** (kept separate, as for runs).
3. **One discussion agent.** `Agent/discussion` (`model.tier: coding`, tools `read`, `grep`, `glob`,
   `propose_review_finding`) with the `review-discussion` skill: read the item's inputs (signal, pr-context, review
   reports, branch findings) and the code, answer with `path:line` evidence, Mermaid where useful, never change code,
   and propose a finding when the human wants something in the review.
4. **Proposals, not posts.** The factory MCP tool `propose_review_finding` (`{path?, line?, startLine?, side?,
   severity, message, suggestion?}`) is authorized only for a Discussion's token. It validates the finding against the
   item's **live review report** type through a **finding-appender registry keyed by ArtifactType** (rule 4; first:
   `pr-review-report`, `code-review-report`), including ADR-0136's path rules, and returns a repair error on a bad
   finding. An accepted proposal records nothing but its observed tool answer (`{accepted, proposal: {id, …}}`); it
   changes no state.
5. **Confirm appends; nothing is posted directly.** The console renders a proposal as a confirm card (edit severity and
   message, **Add to review** / **Discard**). Confirm (`POST /api/v1/discussions/{name}/proposals/{id}/confirm`, UI
   listener only, rule 8) records the decision in `spec.decisions` and creates a **new version** of the item's live
   review report: the finding appended with `raisedBy: [{branch: "discussion", findingId: <id>}]`, validated with the
   type's JSON Schema (the same validator as `publish_artifact`), the same stage/producer, annotated with the discussion,
   the proposal and the confirming principal; the old version is superseded (artifacts stay immutable). The verdict gate
   and the `prReview` outbox effect post it as before — every review comment is still written by the factory.
   Discard records the decision only. The confirm is idempotent and heals: a confirm interrupted between creating its version and
   superseding the old one leaves two live versions, and the next confirm supersedes every live version but the newest
   (an amendment is newer than what it amends) before it appends.
6. **Refuse after the gate.** A confirm is refused (409, the card says why) when the report's gate was already decided
   — a live Approval of the report's stage decided after the report was recorded — or a publication owned by the item
   was enqueued after it. The check runs again after the new version is created; a gate decided in between rolls the
   new version back (deleted, the old one stays live) and the confirm is refused. The publication check is item-wide on
   purpose: which stage posts a report is the workflow's choice (an effect names it by `artifactRef`), so it is not
   derivable from the report's stage generically. The human adds the point in a later round (a restart or a follow-up round); the factory never
   edits a review it has already approved or posted.
7. **Where.** A **Discuss** button in the item header (and on a review report) opens a **non-modal, resizable right-hand
   panel** beside the item page — not a tab — so the human can keep reading the page while discussing and use it side
   by side with the forge. Its open state and width persist per browser (localStorage) and survive tab switches within
   the item. It streams answers, renders Markdown and Mermaid with the console's `Markdown` view, shows tool calls as
   collapsible parts (which file and lines were read), and proposals as cards.
8. **Routes (UI listener only):** `POST /api/v1/workitems/{name}/discussion` (open), `GET /api/v1/discussions/{name}`
   (history, proposals, decisions), `POST /api/v1/discussions/{name}/turns` (one turn, streamed as SSE),
   `POST /api/v1/discussions/{name}/proposals/{id}/confirm|discard`. The Next proxy forwards exactly these paths.

## Panel features (amendment, same item)

8. **Cite a passage.** The M29 selection popover gains **Ask in discussion** (no second popover): on a rendered
   artifact beside Feedback and Ask, and cite-only on the discussion panel's own answers. It opens the panel and adds
   the passage as a removable quote chip (several allowed). A turn carries `quotes[{text, source}]`; the control plane
   composes them as Markdown blockquotes with their source (`<artifact> (<type>)` or `discussion answer`) before the
   message (`discussion.Compose`), which is what the agent reads and what the record keeps; the user's bubble renders it.
9. **New conversation.** `POST /api/v1/discussions/{name}/reset` (UI listener, proxy allow-list; a confirm in the
   console) starts a new conversation **in the same host**: the manager records a `conversation` boundary entry (its
   number) in the transcript and sends later turns with that number; the host, seeing a new number, closes its OpenCode
   session and opens a fresh one in the same process — same checkout, same token, no relaunch. Nothing is deleted: the
   read route returns only the turns after the last boundary and counts the earlier ones. A new session (after idle or a
   restart) also starts a new conversation, so the panel never shows turns the agent cannot see. **Proposals belong to
   the discussion, not the conversation**: a still-pending one from an earlier conversation stays listed and
   confirmable; decided ones of earlier conversations are hidden.
10. **Maximize / restore and Enter.** A header button toggles the panel between its side width and the whole content
    area right of the navbar (navbar and header stay visible); width and state persist per browser. Enter sends,
    Shift+Enter is a new line, Ctrl/Cmd+Enter still sends.

## Consequences

- A discussion answers in seconds after warm-up and sees the item's code at its current state; it never writes code,
  status or a review on its own.
- The warm session is in-memory: a restart or idle timeout costs one more warm-up, never a lost record.
- Generic for every workflow; adding to a review is limited to registered report types.

## Open questions / decisions taken

- **One thread per item.** Several threads are a seam (`Discussion` name per thread later).
- **Read-only code.** Enforced by the read-only bind and withheld tools; the overlay directories are OpenCode's state.
- **A discussion follows the item's code at open.** A candidate that moves while a session is warm is picked up on the
  next session (after idle or a reopen); the console shows the commit the session reads.
- **Transcript sequences:** the store keys entries by source, so a restarted session continues the reported sequence
  from the highest reported entry; observed entries have their own sequence.
- **Concurrency limit refuses** rather than evicting another human's session.
