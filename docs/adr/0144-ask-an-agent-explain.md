# ADR-0144: Ask an agent — fast, read-only explain answers, from the popover and from Rivet

- **Status:** Accepted
- **Date:** 2026-11-30
- **Supersedes in part:** ADR-0107 §4 (an ask is a durable AgentRun), ADR-0140 §1 "Ask" (the ask is an M8 ask run),
  ADR-0142 §6 (Rivet's `ask_agent` creates an ask run)
- **Inherited from:** v1 ADR-0012 §4 (follow-up "explain" conversations, side-effect free), reshaped

## Context

Asking about a passage (ADR-0140) created a full `AgentRun` for the producing agent: a workspace, the bwrap sandbox,
the OpenCode host and the agent's complete prompt and tools. Live on `spectre-…-moiqe` a question to the `architect`:

1. took ~48 s to answer;
2. returned `"run completed"` — the agent's answer was never captured as the answer;
3. **was not read-only**: the architect did what an architect run does and published a new `adr` artifact onto the
   item (`factory_publish_artifact`). "Ask changes nothing" (ADR-0140) was violated.

An ask is a question about work already done. It needs the agent's perspective and the record of what it did, not a
sandbox, a workspace or authoring tools. And the human wants to ask both from a selected passage and in conversation
with Rivet (ADR-0142).

## Decision

### 1. One explain capability, behind one port

An **`Explainer`** port answers a question in the voice of the agent that did a piece of work:

`Explain(ctx, ExplainRequest{ WorkItem, Run, Question, Quote?, Thread? }) → stream of text`

The target is a **run** (the producing run of an artifact, a step's run). Rivet may also name a **stage/step** or an
**artifact**; the adapter resolves it to the newest live (not superseded) run. The answer streams.

### 2. How an answer is produced (no sandbox, no tools that write)

The implementation runs in the **UI's chat loop** (the Next route that already reaches the model only through the
factory proxy with a scoped token, ADR-0107 §2), so it streams in seconds and is observed by the proxy (rule 14):

- **System prompt:** the producing agent's own persona (`Agent.spec.prompt`, rule 22) plus a fixed **explain contract**:
  answer the question about your earlier work; quote it; say what you did and why; if you do not know, say so; never
  produce or change artifacts, code or decisions; suggest Feedback or a restart when a change is warranted.
- **Context, bounded and just in time:** the quoted passage and the artifact it belongs to; the run's declared inputs
  (by name, content on demand); and the run's **observed transcript** — the factory's own record of the model and tool
  calls (summarised and trimmed to a token budget, newest and quote-relevant parts first).
- **Tools:** read-only only — `get_artifact`, `get_run_input`, `get_transcript_page` over the read-only UI API. No
  `publish_artifact`, no code execution, no write route. The model tier is the agent's tier (rule 17).

### 3. The record

Every question and answer is recorded as an **`Explanation`** — a small runtime kind owned by the WorkItem:
`spec { workItemRef, runRef, agentRef, quote?, question, askedBy (Principal), via: popover|rivet, thread? }`,
`status { phase: Answering|Answered|Failed, answer, model, at }` written by the explaining side. It is listed under the
run ("Ask this agent", ADR-0140) and in the item's history. A follow-up question carries the previous `Explanation` of
the thread, so a conversation continues with its context. Explanations never feed a run's inputs and never move an
item.

> The answer is produced by the chat loop and written back through a narrow UI-listener route
> (`POST /api/v1/explanations/{name}/answer`, only for an `Answering` explanation, once). The authoritative record of
> the model call stays the proxy's observed record.

### 4. Two entry points, one capability

- **Popover → Ask (read-only)** (ADR-0140): sends `{run, quote, question}`; the answer **streams into the popover**;
  "Continue in Rivet" opens the thread in the chat.
- **Rivet's `ask_agent` tool** (ADR-0142): `ask_agent({ run? | stage?/step? | artifact?, question, quote? })`, resolved
  from the page context when omitted ("ask the architect why…" on an item page → that item's architect run). The answer
  is rendered as a distinct **agent answer part** with the agent's name and a link to the run; Rivet may summarise it
  but never rewrites it. Rivet can ask several agents in one turn.

### 5. Escalation to the code (deferred seam)

When the transcript cannot answer (e.g. "does this hold in the current code?"), a later **"Dig into the code"** may run
a **read-only** run (no write tools, read-only workspace, final message captured as the answer). Not built now; noted
as a seam.

### 6. Cleanup

The durable ask-run path (`POST /api/v1/chat/asks`, the `chat-ask` AgentRuns, `factory.ai-dlc.io/ask-run`) is removed;
existing ask runs stay as history. Artifacts produced by ask runs are labelled superseded (never deleted) so they no
longer count as the item's outputs.

## Consequences

- Asking is fast (streamed, seconds) and cannot change anything: no write tools exist on the path.
- The same capability serves the popover and Rivet; both are recorded as `Explanation`s under the run.
- Answers rest on the observed record of what the agent did; questions about the code itself need the deferred
  escalation.

## Alternatives considered

- **Keep durable ask runs, restricted to read-only tools.** Slow (sandbox start, 30–60 s) for questions that the
  transcript usually answers; kept only as the deferred escalation.
- **Answer from the artifact alone.** Loses the agent's reasoning and tool evidence; the transcript is what makes the
  answer the agent's.
