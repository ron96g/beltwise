# ADR-0119: The scoped tool surface speaks MCP

- **Status:** Accepted
- **Date:** 2026-11-29
- **Extends:** ADR-0080 (the run job and the scoped tool surface — interface 3), ADR-0118 (context/skills/agents through
  OpenCode), ADR-0117
- **Relates to:** C3 (`ToolServer`)

## Context

The factory's tools are exposed to the data plane over a **bespoke HTTP surface** (`/tools/`), called by the runner with
a run-scoped token (ADR-0080 §5). Meanwhile the factory already models **MCP servers it consumes** — `ToolServer`
(`tool-servers/tool-servers.yaml`), an agent's `toolServerRefs` — which is **C3**. OpenCode V2 consumes MCP servers
natively (`mcp.servers`) and, by default, reaches their tools through its **Code Mode** `execute` tool under the
server's namespace — so the tool catalog is **not** listed with full definitions in every request (that only happens if
`execute` is denied or a server sets `codemode: false`). MCP is the official standard; using it for the factory's own
tools removes a bespoke protocol and a bespoke data-plane client.

## Decision

### 1. The scoped tool surface is an MCP server

Interface 3 (the scoped tool surface) is served as **MCP**, not a bespoke HTTP shape. The factory's tools are registered
once as MCP tool descriptors (name, description, JSON Schema) over the existing handlers; the server is reachable over
the control-plane socket.

### 2. The factory's own tools are a `ToolServer`, presented automatically

The factory's tool surface is a `ToolServer` (C3) that the factory **owns and presents automatically** to every run, so
an agent's tools all come from `toolServerRefs` — whether the server is the factory or a third party. The agent's
declared `tools`/`toolServerRefs` narrow the set.

### 3. Only the authoritative tools are the factory's

The factory's MCP server carries the tools that need the factory's **authority**: `publish_artifact` (authorization
against the run's declared outputs) and, later, ask-a-human, propose-issue, publish, and the `finish`/report contract.
The **read-only code tools are removed**: OpenCode runs in the sandbox with the workspace mounted read-only, so its
**native** `read`/`grep`/`glob` already give scoped, just-in-time code access — the factory must **not** re-implement
what OpenCode ships.

### 4. The factory does not disable Code Mode (and does not enable it either)

The factory exposes only the **authoritative** tools, so the set it advertises stays small. It **never sets
`codemode: false`**, and it does not need to: Code Mode is off because the factory's **own policy denies the `execute`
action**. In the embedded `@opencode/sdk` (v2.4.2) Code Mode is available only when
`!policy.denied("execute") && services !== undefined && flags.enabled("full_codemode")`: the SDK supplies `services`
itself (its session runner passes them into the tool snapshot), the `full_codemode` flag is off in release builds, and
the factory's materialized permissions (`DENY_ALL` + the declared tools) never allow `execute`. So the factory's MCP
tools are listed **directly** under the server's namespace (`factory_<tool>`). The factory's contract is the
**negative** one (it does not disable Code Mode); enabling it would mean allowing `execute` and turning on the WIP
`full_codemode` flag — deliberately **not** done, because the factory carries only a couple of authority tools, so the
progressive-disclosure saving is negligible while the capability (arbitrary JS, plus `full_codemode`'s `path`/`Bun`
globals) is real.

**Deferred as an optional optimization.** Enabling Code Mode is a small change — allow the `execute` action in the
materialized permissions and set the `full_codemode` flag (`experimental.full_codemode` or `OPENCODE_FLAGS`) — so it can
be revisited if the factory's tool surface grows enough for progressive disclosure to matter. It is **not** on now.

### 5. The authority is unchanged

The MCP server **is** the factory's tool surface: the run-scoped token identifies the run; `publish_artifact` still
authorizes against the run's declared outputs and is **observed** (rule 14); no secret enters the sandbox (rule 16);
the tool surface and the model proxy are the only reachable destinations (rules 18/19). MCP is transport, not authority.
Code Mode's `execute` also provides `fetch`, so the endpoint cannot be "hidden" — enforcement is by token and
authorization, which it is.

### 6. Transport (no-network sandbox)

The sandbox has no network, so the factory's MCP server is reached through a small **stdio MCP shim** inside the sandbox
that proxies to the control plane over the unix socket (OpenCode `mcp.servers` `command`), unless OpenCode's client
accepts a unix-socket URL (to be verified).

## Consequences

- **One standard** (MCP) for both consuming and exposing tools.
- The data plane **drops its bespoke tool client**; OpenCode consumes the factory's tools natively.
- The **prompt stays small** (the factory's tool set is small, and it does not disable Code Mode).
- The factory's authority is preserved.
- **Fewer tools**: OpenCode's native file tools replace the factory's code tools. This **supersedes the M3 code-tools
  criterion** (AC-M3-5): scoped code access is delegated to OpenCode's native file tools on the read-only workspace
  mount, and the factory exposes no read-only code tools.

## Alternatives considered

- **Keep the bespoke HTTP surface.** Rejected: a custom protocol where an official standard fits, and it needs a
  bespoke data-plane client.
- **MCP-ify the read-only code tools too.** Rejected: OpenCode ships them; re-implementing duplicates and adds tools.
- **`codemode: false`.** Rejected: it lists every tool's full definition in every request — the opposite of a small
  prompt.
