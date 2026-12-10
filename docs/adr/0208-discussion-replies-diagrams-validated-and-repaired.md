# ADR-0208: Mermaid diagrams in discussion replies are validated and repaired

- **Status:** Accepted
- **Date:** 2026-12-08
- **Amends:** ADR-0191 (discussion turns), ADR-0160 (where diagrams are parsed)

## Context

ADR-0160 parses every ```` ```mermaid ```` block with Mermaid's own parser through the `diagram.Validator` port, but
only in `publish_artifact`. A discussion (ADR-0191) streams the agent's reply straight to the Discuss panel, so a
diagram Mermaid refuses was shown broken (item `controlplane-pull-requests-665`).

## Decision

1. **Check after the turn.** When a discussion turn's reply ends, the `discussion.Manager` extracts its mermaid blocks
   (`contentcheck.Diagrams`) and parses them with the same `diagram.Validator`, injected in the composition root
   (`Manager.Diagrams`; nil skips the check). ADR-0160's bounds apply (`diagram.Oversized`).
2. **Repair once.** If Mermaid refuses a block, the manager sends the same session **one** factory-initiated turn: a
   fixed `[factory]` message naming each refused diagram with Mermaid's message and line (and its body), asking for the
   corrected diagrams only, one block each, in order. Never a second repair per user turn.
3. **What the console shows.** The repair's text is not streamed; its tool calls are. The turn's `end` event — which
   already replaces the turn's streamed text in the panel (ADR-0191) — carries the reply with each corrected block that
   now parses swapped in. No new event kind, no UI change. A block that is still refused, a failed repair turn, a
   missing correction, or a parser that is unavailable/timed out/over the bounds keeps the reply as it was and appends a
   visible note (`Diagram could not be repaired` / `Diagram could not be validated` + Mermaid's message or the reason).
   An unavailable parser never blocks the chat: unlike publish (which fails closed) the reply is shown, marked.
4. **Recorded (rule 14).** Reported: the original reply (`assistant-original`), the repair message (`factory-repair`,
   factory-initiated), the repair reply (`repair-reply`), then the shown answer (`assistant`, what the history renders).
   Observed: each parse result (`diagram-check`, JSON with the errors or the fault).
5. **Authority unchanged.** The discussion stays read-only; the repair is a turn like any other.

**Seam:** Rivet (M31) and Ask an agent (M33) stream replies too; they can reuse the same check (a validator and the
pure `RepairMessage`/`ApplyRepair`) later.

## Consequences

- The repair exchange stays in the session's conversation, so the agent's later turns see the `[factory]` request
  and its own correction; nothing is hidden from it.
- The repair request is recorded with the turn's reported entries because it is part of the conversation the runtime
  answered; the factory's own judgement (each parse and its result) is the observed record (rule 14).

- A broken diagram costs one extra turn (seconds) and is otherwise shown fixed or plainly marked, never as fine.
- The history shows the repaired answer; the original is kept in the record.
