# ADR-0169: The factory is an MCP server for agentic clients (read and ask)

- **Status:** Accepted (design; implementation is item X1)
- **Date:** 2026-12-01
- **Builds on:** ADR-0142 (Rivet: page context, read tools over the read-only UI API), ADR-0144 (ask an agent:
  `Explainer`, `Explanation`), ADR-0119 (the run-facing tool surface speaks MCP), ADR-0105/SEC-15/16 (the UI listener
  is human-facing; decide routes never on the runtime-facing listener), AGENTS.md rules 8, 9, 14

## Context

A human reviewing a pull request often works with a **local coding agent** (e.g. OpenCode) next to the diff. The
factory already holds everything that review needs — the verdict and findings, the plain-language explanation with
diagrams, the `pr-context` (discussion and CI), the research notes, the runs and their transcripts — and can answer
follow-up questions in the voice of the agent that did the work (M33). Today that is only reachable through the
console. Agentic clients speak **MCP**; the factory should be an MCP server they can connect to.

The factory already serves MCP **inward**: the run-scoped tool surface (`/mcp` on the control-plane socket, ADR-0119)
for runs inside the sandbox, authorised by run tokens. That surface is runtime-facing and must stay separate. This is
a second, **outward**, human-facing server.

## Decision

### 1. A human-facing MCP server, read and ask only

- The server offers **reads** (everything the console can show) and **asks** (M33 explanations). It offers **no
  write**: no gate decisions, no feedback, no restart, no item creation. An AI client must never approve or steer the
  factory on a human's behalf (rule 8); writes stay in the console with its confirm paths (ADR-0142 §4).
- An ask is read-only by construction (ADR-0144): it changes nothing in the item, and it is **recorded** as an
  `Explanation` like a console ask, attributed to the client (rule 14).

### 2. Where it runs: beside the tools it exposes

```mermaid
flowchart LR
  OC[local agent<br/>OpenCode, Claude, …] -->|MCP streamable HTTP| R[console server<br/>127.0.0.1:3000/api/mcp]
  BR[browser: Rivet chat] -->|chat route| R
  R --> REG[one tool registry<br/>read tools · ask · resources · prompts]
  REG -->|server-side read seam| UIAPI[UI API 127.0.0.1:8083<br/>read-only + explanations]
  REG -->|Explainer| PX[model proxy<br/>agent tier, scoped token]
  RT[run in sandbox] -->|run-scoped MCP| CP[control-plane /mcp<br/>tool surface, unchanged]
```

- The MCP endpoint is served by the **console's Next server** at `/api/mcp` (Streamable HTTP, the official
  `@modelcontextprotocol/sdk`), because the read tools (Rivet, ADR-0142) and the Explainer (ADR-0144) live there. The
  tools are defined **once** in a registry and exposed through two transports — Rivet's chat and MCP — so they never
  drift (rule 4, rule 20: no second implementation in Go).
- It reads only through the existing **server-side read seam** to the UI API (ADR-0109); it never talks to the
  Kubernetes API or the runtime-facing listener.
- **Local only for now:** it binds where the console binds (loopback). The factory has no auth yet (rule 9): every
  call carries a `Principal` seam recorded as `mcp (unauthenticated)`; exposing it beyond loopback requires the auth
  increment (tokens), never a flag that opens it.

### 3. Tools — generic, workflow-shaped

The tools follow the factory's own model — item → phases → stages → steps/runs → artifacts — so they work for **every**
workflow (`factory-plan`'s plan, spec, design, Units, verification; `pr-review`'s explanation and verdict; a release
rollout's proposal), and a new workflow or artifact type needs no new tool (rule 4). Nothing is specific to reviews.

| Tool | Returns |
|---|---|
| `find_item` | items by source URL (a pull request, an issue) or `owner/repo#n`, by name, or by search; newest first |
| `get_item` | phase, stage, state, blocked reason, the PR/publications, the decision ledger, and the item's **workflow**: phases → stages (state, gate and its decision) → steps (run, outcome) |
| `get_result` | the item's **result**: the artifacts the last approved gate covered (C23's Result, `GateSummary.reviews`), rendered as text — for a review the verdict and explanation, for a plan the plan, … |
| `get_stage` | one stage: its steps and runs, its inputs and outputs (artifact references), its gate (criteria, decision, reason), its checks |
| `list_artifacts` | an item's artifacts filtered by type, stage, round; live by default, superseded on request |
| `get_artifact` | one artifact's content (bounded, paged), its ArtifactType (format, description, schema version) and provenance (run, stage, round) |
| `download_artifact` | the full artifact as an MCP resource / file payload (JSON or Markdown as stored), for the client to save or attach |
| `list_runs` / `get_transcript_page` | runs of an item or stage; the **observed** transcript, paged (reported events marked as such) |
| `list_open_actions` | what waits for a human (gates, clarifications, blocked items) — read only |
| `ask_agent` | a question to the agent of a run or of the run that produced an artifact (optionally quoting a passage) — answered by the Explainer in that agent's voice, read-only, recorded as an `Explanation`, streamed as progress where the client supports it |

All outputs are bounded and paged (as Rivet's), secrets redacted, superseded output marked. Artifact content is returned
as stored plus a readable rendering for JSON types (the M26 schema-driven text), so a client can use either.

### 4. Resources and prompts

- **Resources:** `factory://items/{item}`, `factory://items/{item}/stages/{stage}`,
  `factory://items/{item}/artifacts/{artifact}`, `factory://items/{item}/runs/{run}/transcript` — so a client can
  attach any artifact (a plan, a design, a review report) to its context; resource content is the same bounded payload
  as the tools, and `download_artifact` returns the full stored content.
- **Prompts** are thin, generic recipes over the tools, registered like renderers (one per use, no tool of their own):
  `work-with-item` (arguments: item or URL) — "load this item's workflow and result, then help me with it; ask the
  responsible agent when something is unclear"; `review-with-factory` (arguments: pull request) — the review recipe
  (find the item, read its result and the discussion, ask the reviewer about unclear findings); `explain-blocker`
  (arguments: item) — the blocked reason, the related run, and an ask to its agent. New recipes (e.g. "continue from
  this plan") are added as prompts without new tools.

### 5. Asking follow-up questions

```mermaid
sequenceDiagram
  participant C as local agent
  participant M as factory MCP
  participant E as Explainer (M33)
  C->>M: find_item(url: telekom/controlplane#883)
  C->>M: get_result(item) → verdict + finding #1 (blocking: Content-Type undefined)
  C->>M: ask_agent(artifact: pr-review-report, quote: finding #1, "show the failing path and a fix")
  M->>E: explain in the reviewer's voice, read-only tools only
  E-->>M: answer (cites files/lines)
  M-->>C: answer + Explanation name
```

`ask_agent` resolves the target run from the item (default: the run that produced the quoted artifact), uses the
agent's prompt + the explain contract and the run's observed transcript (ADR-0144), and is bounded in tokens and time.
The questions and answers appear in the console's run inspector like any other ask.

### 6. Scope (rule 13)

- No writes. A later ADR may add **draft-only** feedback (the human still submits in the console).
- Loopback only until auth exists; no per-user identity beyond the `Principal` seam.
- No server-initiated sampling or elicitation; the client asks, the factory answers.

## Consequences

- A reviewer's local agent can pull the factory's whole review of a pull request and interrogate the reviewing agent
  without the console, while all authority stays with humans in the console.
- Rivet's tools gain a second transport; changes to a tool reach both.
- The console server becomes an API surface for agents; its bounds and redaction now matter for MCP clients too.
- Item **X1** in AGENTS.md §4 implements this with acceptance tests: an MCP client (the SDK's client) connects to the
  console server against the stub UI API, finds an item by PR URL, walks its workflow (`get_item`, `get_stage`), reads
  its result and an artifact (tool and resource), downloads an artifact, uses a prompt, and asks an agent (Explainer
  faked) — and no write tool exists.
- Extending beyond reads later (e.g. continuing an item from its plan in a local agent) adds prompts and, under a
  new ADR, draft-only actions — the generic read tools stay as they are.
