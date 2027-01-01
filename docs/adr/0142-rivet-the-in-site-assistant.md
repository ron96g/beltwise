# ADR-0142: Rivet, the in-site assistant that can do everything

- **Status:** Accepted — Superseded in part by ADR-0144 (§6); amended by ADR-0222 (§2 page context carries the signed-in user)
- **Date:** 2026-11-30
- **Supersedes in part:** ADR-0107 §5 (the chat may only query and ask); amends ADR-0107 §2/§3
- **Builds on:** ADR-0107 (assistant-ui, the chat loop behind the model proxy, WebMCP page tools, durable asks),
  ADR-0133 (restart, the change stream), ADR-0135 (the human's decide routes), ADR-0140 (select → feedback or ask)

## Context

The console has a floating assistant (bottom-right button, ADR-0107). In practice it did not answer: with
`--services-socket` (required by the bwrap backend) the control plane served the model proxy **only** on the unix
socket, while the chat route posts to the proxy over TCP, so every turn failed and the browser only showed "An error
occurred." That is fixed (the services mux now listens on both; the TCP address stays loopback in local runs), but it
exposed two gaps:

1. **It knows too little.** Its tools are five WebMCP page tools (`list_items`, `open_item`, `filter_items`,
   `get_item_evidence`, `get_transcript`) and one server tool (`ask_agent`). It cannot browse the resource kinds the
   console shows (Workflows, Agents, Skills, Sources, Repositories, ModelProviders, Approvals, …), does not know which
   work item the human is looking at, and cannot read artifacts, gates, decisions, feedback or failures.
2. **It can do nothing.** ADR-0107 §5 forbids any action, so every console action (restart, sync, new item, approve,
   answer, feedback, re-review) needs the human to find the right button — the assistant can only describe it.

The goal is one assistant that can answer anything about the factory and the active work item, and carry out any
console action — without breaking rule 8 (AI proposes, humans approve) or rule 14 (everything an agent does is
recorded).

## Decision

### 1. One assistant with a name: **Rivet**

The assistant is called **Rivet** (the small part that holds the factory together). Its persona and instructions are an
**`Agent` definition CR** (`agents/rivet.md` → `Agent/rivet`, rule 22), not a string in the UI: the chat session
endpoint (`POST /api/v1/chat/sessions`) resolves `Agent/rivet` and returns its prompt and `model.tier`, so the persona is
authored, reviewed and applied like every other agent and the model comes from the `ModelProvider` mapping (rule 17).
The UI shows the name and an avatar on the launcher and in the thread.

### 2. Rivet always knows where the human is

Every turn carries a small **page context** from the client: the route, the active work item (if any), the selected
phase/stage/run, and the text the human has selected (ADR-0140's selection layer). The chat route turns it into a short
system note ("The human is viewing work item X, stage Y; selected text: …"), never the item's full content — Rivet reads
details through tools on demand (the same just-in-time principle as ADR-0118). A `get_page_context` tool returns it
explicitly.

### 3. Read tools: everything the console can read, server-side

The chat route gets **server-side read tools** over the read-only UI API (the same server-side seam as the console,
ADR-0109 — the browser never calls the control plane):

| Tool | Reads |
|---|---|
| `list_kinds`, `list_resources`, `get_resource` | the resource browser (ADR-0130): every browsable kind, a kind's list, one object's YAML (`managedFields` stripped, never a secret) |
| `list_items`, `get_item` | work items; an item's detail (stages, gate, failures, units, metrics, feedback) |
| `get_artifact` | an artifact's content, rendered to Markdown with the same per-type summaries as the console (ADR-0137/0139) |
| `get_run`, `get_transcript` | a run's provenance, outcome and observed/reported transcript (bounded, paged) |
| `get_open_actions` | what waits for a human: open approvals (criteria, what they cover), clarifications/decisions, draft feedback |

Results are bounded and paged so a long transcript cannot flood the context. The WebMCP page tools stay (§5).

### 4. Action tools: Rivet prepares, the human confirms (rule 8)

Rivet gets **action tools** for every console write route — `restart_item` (stage/step), `sync_source`,
`create_item`, `refresh_item`/`rereview_item` (M30), `add_feedback`/`submit_feedback` (ADR-0140), `answer_clarification`,
`answer_decisions`, `decide_approval`. They are **human-in-the-loop tools**: the model's tool call renders an
**action card** in the thread that states exactly what will happen ("Reject gate review-verdict of item X and send it
back to analyze, with this reason: …") with **Confirm** / **Edit** / **Cancel**. Only the human's Confirm executes it,
through the **same** UI-listener route the button would call (ADR-0131/0133/0135/0140) — no new authority, no bypass.

- Rivet **never** executes a write on its own; an unconfirmed card does nothing and expires with the turn.
- For **gate decisions and decision answers** Rivet may draft the reason/answers, but the card shows the gate's
  criteria and what it covers, and the human's Confirm is the decision (rule 8). It never approves "because the
  checks are green".
- The principal recorded on the resulting spec write is the human's (`console (unauthenticated)` until auth, ADR-0135)
  with `via: rivet` recorded alongside, so the audit shows the assistant prepared it.
- Rivet has **no** route the human lacks, and none on the runtime-facing listener (SEC-15/16).

### 5. WebMCP stays the page's tool surface

The page keeps registering its tools with the official `@w3c/webmcp-polyfill` (`document.modelContext.registerTool`),
and they stay assistant-ui frontend tools: navigation and view tools (`open_item`, `filter_items`, plus `select_phase`,
`open_stage`, `open_run`, `scroll_to_action`) so Rivet can **show** the human what it talks about. The action tools of
§4 are deliberately **not** WebMCP tools: an external WebMCP client (a browser agent) gets the page's read/navigation
tools only, never the write actions, since it has no confirm card.

### 6. Asking the factory's agents

`ask_agent` stays (durable asks, ADR-0107 §4) and gains the passage form of ADR-0140: Rivet can ask the agent that
produced an artifact about a quoted passage and relay the answer, and the ask appears under that run's "Ask this agent".

### 7. Everything Rivet does is recorded (rule 14)

Model calls are already observed by the proxy. Rivet's **tool calls** (read and action, including confirms/cancels) are
recorded per chat session on the control plane alongside the session (a seam today: chat sessions are not yet a kind;
the recording lands with the session store, and until then the proxy's observed record plus the resulting spec writes
are the record). Errors are shown in the thread with their real cause — a failing proxy, a missing model mapping, a 409
from a route — never a bare "An error occurred."

### 8. Scope and order

1. Fix and prove the chat answers end to end (done: both listeners) and surface real errors.
2. `Agent/rivet`, page context, read tools (§1–§3).
3. Action tools with confirm cards (§4), the extra WebMCP navigation tools (§5), the passage ask (§6).
4. Tool-call recording with the chat session store (§7).

## Consequences

- The human can ask Rivet anything about the factory, its definitions and the item on screen, and have it carry out
  any console action with one confirm — the console's buttons remain, Rivet is a second way to reach them.
- No new authority: every write goes through an existing UI-listener route and needs a human click; gates are still
  decided by a human.
- The persona is a definition CR, so changing Rivet is an applied, reviewed change like any agent.
- The chat route grows a tool registry (read tools, action tools) — registered, not switched (rule 4).

## Alternatives considered

- **Let Rivet act autonomously on low-risk actions (sync, refresh).** Rejected for now: one consistent rule (every
  write is confirmed) is easier to trust and audit; revisit with auth and per-action policies.
- **Expose the action tools over WebMCP too.** Rejected: an external browser agent would get write actions without the
  confirm card.
- **Inline the active item's full detail into the prompt.** Rejected: large and stale; tools read on demand.

### 9. Replies read as Markdown

Rivet's text renders as GFM Markdown with assistant-ui's official `MarkdownTextPrimitive`
(`@assistant-ui/react-markdown` + `remark-gfm`), in the console's `.sf-markdown` styling (the same as artifacts);
console links navigate client-side (`next/link`), external links open a new tab. The thread's message parts render
through a **part-renderer registry** (`registerAssistantPart`), so a new part kind (an A2UI surface, ADR-0143) is
registered, not edited in.

## Resolved questions (implementation, M31)

- **Default tier: `fast`** (`Agent/rivet` declares it; the session falls back to `fast` without the CR).
- **Threads stay client-side** (ADR-0110/0111); there is no `ChatSession` kind. §7's recording uses the existing
  seam: every tool call and tool result travels in the model messages the proxy observes and records under the
  session's scoped token, and a confirmed action is recorded on the spec write it causes — the principal becomes
  `console (unauthenticated) via rivet` through the `X-Factory-Via: rivet` marker (only that value is honoured, and only
  routes that record a principal — decide, answer, feedback — carry it). A per-session tool-call store lands with a
  `ChatSession` kind, if ever.
- The card's **Edit** edits the action's arguments in place before Confirm; Cancel returns a tool result so Rivet
  says nothing was sent.
