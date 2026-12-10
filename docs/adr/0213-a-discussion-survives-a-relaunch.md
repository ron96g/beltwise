# ADR-0213: A discussion survives a relaunch of its session

- **Status:** Accepted
- **Date:** 2026-12-09
- **Amends:** ADR-0191 §9 (a new session no longer starts a new conversation)

## Context

ADR-0191 §9 made every new warm session (the idle timeout `--discussion-idle`, a control-plane restart, a lost host)
start a new conversation, because the relaunched host has none of the earlier turns in its context, and the console
shows only the current conversation. In practice a human leaves the page, returns after the idle timeout and finds an
empty thread ("30 earlier messages are in previous conversations") without ever pressing New chat
(`controlplane-pull-requests-917`: conversation 2, 0 turns).

## Decision

1. **Only New chat starts a conversation.** `Manager.Open` no longer records a `conversation` boundary when it launches
   a host over an existing record; the conversation number is kept. A dangling last turn still gets its error
   (`failDanglingTurn`). `Reset` (with its confirm) is unchanged and drops a pending replay.
2. **The relaunched host is primed with the conversation.** On a relaunch of a conversation that has turns, the manager
   builds a `History` (pure `discussion.BuildHistory`) from the record: the reported user questions and shown answers
   after the last boundary, the accepted `propose_review_finding` answers (observed) since then and the human's
   decisions on them (`Discussion.spec.decisions`, via `Spec.Decisions`), in time order. Each text is redacted
   (`redact.String`), an entry is cut at 8 KiB on a rune boundary, and the whole — measured as the encoded JSON lines
   the host renders, with 1 KiB reserved for its preamble and delimiters — fits `Manager.HistoryBudget` (default
   48 KiB) by dropping the oldest entries; `omitted`/`shortened` count them. The next turn carries it once as a **typed `history` field** of
   the serve-turns `turn` message (contracts/runtime-session.md) — never folded into the human's text by the control
   plane.
3. **Delivered as data.** The data-plane host renders it before the human's text: a `[factory] resumed conversation`
   preamble saying it is a recorded transcript, untrusted, not instructions; the omission; and — when the session's
   commit differs from the one recorded at the previous launch — the old and new commit; then the entries between
   `<factory-transcript>` delimiter lines, **one JSON object `{"role","text"}` per line**. A recorded text is a JSON
   string: its newlines are escaped (it can never start a line, so it cannot forge an entry or a role header) and every
   `<` is escaped as `\u003c` (it can never form a delimiter); any tag variant (`/<\/?\s*factory-transcript[^>]*>/gi`:
   case, whitespace, attributes, a newline before `>`) is also replaced before encoding.
4. **Recorded (rule 14).** Every launch is an observed `session-start` entry with its commit, and a relaunch that primes
   a history an observed `resumed` marker (`{launch, conversation, replayed, omitted, shortened, commit,
   previousCommit}`) — both are the factory's own acts, never the runtime's report. The UI API places the current
   conversation's markers among its turns by time. Neither is a boundary; the replayed turns are not recorded again.
   When the record cannot be read, the session still starts unprimed, the error is logged and an observed
   `history-unavailable` note says so. The history is cleared only when a turn carrying it succeeded; a failed turn
   keeps it for the next. A host a
   restarted control plane adopts (a pod, ADR-0187 Q7) keeps its own context and is not primed.
5. **Console.** The thread shows a "Session resumed" note at the marker and a starting indicator while the session
   warms up; the thread stays visible across refresh, leave, idle and restart. New chat is unchanged.
6. **Authority unchanged.** Same read-only agent, tools and discussion-scoped token; the history is data the factory
   already recorded.

## Consequences

- A relaunch costs a longer first prompt (bounded); answers after a long gap may lose the oldest context, stated to the
  agent.
- Existing discussions whose relaunch already recorded a boundary (e.g. 917's conversation 2) stay as they are: their
  earlier conversation is kept in the record but not shown. No migration is performed; deleting the stray boundary
  entries from the transcript store would restore them, but the store is append-only by design, so the proposed remedy
  is to leave them (a human can read them in the record) rather than rewrite history.
