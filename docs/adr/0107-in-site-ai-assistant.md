# ADR-0107: The in-site AI assistant (assistant-ui + WebMCP)

- **Status:** Accepted — Superseded in part by ADR-0142 (§5) and ADR-0144 (§4)
- **Date:** 2026-11-28
- **Extends:** ADR-0105 (read-only dashboard), ADR-0106 (dashboard increment), ADR-0080 (agent runtime boundary), ADR-0099 (two-plane architecture), ADR-0017-adjacent (providers via tiers, `AGENTS.md` rule 17)

## Context

The dashboard is a window: it shows items, evidence and transcripts, but a person still has to leave it to ask
anything. This increment adds an **in-site assistant**: a floating chat (assistant-ui) that can (a) **drive the site
itself** through the page's own tools (WebMCP), and (b) **ask the factory's agents** — the agents involved in a work
item's workflow — a question and surface the answer, the way one agent asks another (A2A-like).

## Decision

### 1. assistant-ui is the chat UI

A **floating panel**, opened from a button in the bottom-right corner, **closable and resizable**, built from the
official `@assistant-ui/react` (and `@assistant-ui/ai-sdk`). The thread's source is owned in this repo, not a black box.

### 2. The loop runs in a Next route and reaches the model through the factory proxy

A Next.js route runs the chat loop with the Vercel AI SDK (`streamText`) and streams it to assistant-ui
(`useChatRuntime` + `AssistantChatTransport`). The model is reached **only** through the factory's **model proxy**
(OpenAI-shaped), with a **scoped chat token** the control plane issues for a chat session — so usage, budgets and the
factory's *observed* record stay authoritative (rule 14, rule 17). The UI never holds a provider key.

> **Note (implementation).** The OpenAI-compatible client appends `/chat/completions` to its base URL, so the proxy
> serves that unversioned alias as well as `/v1/chat/completions`. Both are the same strictly model-shaped endpoint;
> the alias lets a client configured with the proxy's `host:port` (the chat route's `FACTORY_MODEL_PROXY`) reach it.

### 3. WebMCP: the page exposes its own tools (official libraries only)

The dashboard registers in-page tools with the **official** `@w3c/webmcp-polyfill` (`document.modelContext.registerTool`,
typed by `webmcp-types`) — navigation and read tools such as `list_items`, `open_item`, `filter_items`,
`get_item_evidence`, `get_transcript`. The **same** tool definitions are exposed to the in-site chat as
assistant-ui **frontend tools**, so the assistant actuates the site instead of guessing at the DOM. Only official
libraries are used (`@w3c/webmcp-polyfill`, `webmcp-types`); `@mcp-b/*` is **not** an official W3C/MCP project and is not
used.

### 4. Agents talk to agents, durably (A2A-like)

The chat's `ask_agent` tool asks an agent involved in a work item's workflow a question by creating a **durable,
recorded run** (a `Conversation`/`AgentRun`) and surfacing the answer. Delegation is a **resource**, never an in-process
call: it survives a restart and is recorded (rule 14). This is the A2A pattern — one agent asking another — expressed in
the resource model.

### 5. The chat has no authority over gates (rule 8)

The assistant may **query** and **ask**; it can **never** approve, decide, answer a gate, or publish. The chat surface
may create conversations/asks only. A gate decision stays a human edit of an `Approval`/`Clarification`.

### 6. Deferred (seams, not decisions)

Persistence of the chat thread, real-time push (SSE/websockets), external agent transports (a browser agent or extension
discovering the page's WebMCP tools is the standard's job), auth and a `Principal`, and a real provider upstream are
**deferred**. The chat is a convenience surface, not new authority.

## Consequences

- A person can ask the factory about an item and watch the assistant open it, filter the list, or pull its evidence —
  without leaving the page.
- The model path, recording and budgets are unchanged (the proxy stays authoritative); the UI adds no provider secret.
- Delegation reuses the resource model, so an "ask" is observable (`kubectl get conversations`) and durable.
- The dashboard is no longer purely read-only: it gains a **chat surface** that may create conversations/asks. ADR-0105's
  "no write/approve/decide route" is narrowed to "no gate/approval/publication route" — the chat surface is explicitly
  separate and cannot touch a gate.

## Alternatives considered

- **Run the loop in the control plane (Go) or the data-plane runner.** Rejected (owner's choice): the Next route with
  the official AI SDK is the supported assistant-ui path, and the proxy keeps the model authoritative.
- **`@mcp-b/*` WebMCP packages.** Rejected: not official; the W3C polyfill is the standard.
- **A synchronous `ask`.** Rejected (owner's choice): a durable, recorded run fits rule 14 and survives restarts.
- **A write UI (approve/answer in the chat).** Rejected: rule 8 — a gate decision is a deliberate human resource edit.
