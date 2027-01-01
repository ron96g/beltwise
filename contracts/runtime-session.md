# Run job API and export contract

The boundary between the control plane and the data plane for executing runs. Versioned by `RUNTIME_PROTOCOL`.

## Session (per work item)

The control plane **pushes** lifecycle commands to a session; the session materializes the workspace and toolchain.

| Operation | Request | Response | Notes |
|---|---|---|---|
| `create` | namespace, work-item ref, seeds (`repository@commit`), resolved sandbox profile, toolchain needs | session status | idempotent per work item |
| `status` | — | `Preparing` \| `Ready` \| `Suspended` \| `Failed` | |
| `suspend` | — | ok | called at a human gate; keeps or drops the workspace |
| `resume` | — | `Ready` | re-materializes from the pinned commit if dropped |
| `dispose` | — | ok | idempotent |

## Run (per execution)

The control plane starts a run within a session; the session spawns an isolated execution.

**Job spec (control → data).** `RuntimeJobSpec`:

```jsonc
{
  "protocol": 1,
  "run": { "namespace": "default", "name": "run-abc-r1" },   // deterministic
  "image": "sha256:…",
  "profile": {
    "name": "go-build",
    "image": "docker.io/library/golang:1.26-bookworm",
    "env": { "GOTOOLCHAIN": "go1.26.11" },
    "tools": [{ "name": "gotestsum", "provides": "bin/gotestsum", "viaType": "goInstall", "with": { "module": "gotest.tools/gotestsum@v1.13.0" } }],
    "network": { "mode": "allowlist", "allow": ["proxy.golang.org"] },
    "filesystem": { "workspace": "/workspace", "rootReadOnly": true, "tmpfs": ["/tmp"] },
    "user": "1000:1000",
    "isolation": { "class": "gvisor" }
  },
  "seeds": [{ "repository": "beltwise", "commit": "c0ffee", "path": "/workspaces/default/item-1/beltwise" }],
  "model": { "baseUrl": "http://control-plane/model", "name": "tier:coding" },
  "tools": { "baseUrl": "http://control-plane/mcp" },
  "agent": { "id": "planner", "system": "…the Agent CR's body…", "mode": "primary", "steps": 40, "tools": ["publish_artifact", "read", "grep", "glob"] },
  "subagents": [{ "id": "code-researcher", "system": "…the subagent's body…", "mode": "subagent", "steps": 40, "tools": ["read", "grep"] }],
  "task": { "user": "…" },
  "skills": [{ "id": "implementation-planning", "description": "Synthesize an implementation plan", "instructions": "…the skill body…" }],
  "inputs": [{ "type": "spec", "description": "the approved specification", "content": "…" }],
  "repositories": ["beltwise"],
  "budgets": { "ttlSeconds": 900 },
  "unit": "u1",
  "outputs": [{ "type": "implementation-plan", "format": "json", "schema": { "$schema": "…", "type": "object" } }]
}
```

**Sandbox profile (control → data).** The control plane resolves the profile named by the item's repository `sandboxRef`
to a `SandboxProfile` **resource** (ADR-0116 §3) and carries the **resolved** profile in the job — image, resources,
env, tools, network, filesystem, user, isolation (`{class, runtimeClassName?}`, ADR-0198: applied by the control plane as
the pod's RuntimeClass — the data plane never chooses it), `acceptWeakerIsolation` and `caches` (ADR-0151: `{name, env}`, mounted by the backend from its cache root with the env var set) — so the data plane applies a resource
rather than reading a definition itself (rules 19, 22). The carried value is **not lossy**: it projects every field of
the resolved definition. The data plane currently **applies the profile's `env`** to the sandbox process (and, later,
its `tools`, `network` and `filesystem`); the remaining fields are carried so the boundary is complete and the data
plane can enforce them as it gains the capability. A tool's `with` payload is the CR's raw JSON — the contract shows it
as a **JSON object** (e.g. `{"module":"…"}`), never a base64 string. The field is absent when the repository names no
profile (the data plane then applies its default).

**Unit (control → data).** When the run is a Unit-implementing attempt (ADR-0114 §2), the job carries `unit` — the Unit
id the run implements — so the data plane knows which Unit of the plan's manifest it is delivering. Absent for a run
that is not a Unit attempt.

**Item repositories (control → data).** The job carries `repositories` — the item's **Repository CR names** (the run's
seeds) — so the agent knows the exact resource name to use as the `<repository>` part of a readiness-check identity,
instead of inventing one from the checkout (ADR-0114 §3). The data plane writes it as `.factory/repositories.json` and
names the repositories in the run's prompt. Absent when the item works on no repository.

**Secrets (control → data, out of band).** `{ modelToken, toolToken }` — never serialized into the job.

**Required outputs (control → data).** A stage may declare the artifact types its run must produce (ADR-0113 §5). The
job carries each as `{ type, format, schema, requirements? }` (`requirements`: a markdown type's content contract as sentences, ADR-0146) — the `ArtifactType`'s format and its JSON Schema — so the agent is told
the required shape (the runner injects them into its system prompt / finish tool description). The delivery is advisory
to the agent: the control plane **still validates** the reported artifact against the schema and rejects a non-conforming
one, so this is never an authority.

**Tool surface (control → data).** Interface 3 is an **MCP** server (ADR-0119 §1), not a bespoke HTTP shape. The job
carries its endpoint as `{ baseUrl }`: the MCP base for a direct caller. Inside the sandbox the run reaches the factory
over the **control unix socket**, whose path is a sandbox fact — the backend bind-mounts it at `/run/control.sock` and
passes it in `FACTORY_SOCKET`, so it is **not** carried in the job (the sandbox has no network). The data plane registers
the factory's MCP server in OpenCode through a small **stdio shim** (`mcp-shim.mjs`) that proxies newline-delimited
JSON-RPC over stdio to `<FACTORY_SOCKET>/mcp` with the run-scoped token (ADR-0119 §6). The factory presents its own tool
server automatically to every run (ADR-0119 §2); it carries only the **authoritative** tools — today `publish_artifact`
(authorization against the run's declared outputs + `ArtifactType` schema validation). The run-end report contract
(`finish`) is **not** an MCP tool: it is the data plane's **local** contract, validated in the OpenCode loop, so the model
cannot get an "accepted" result without ending the run (ADR-0119 §3). The factory never sets `codemode: false`
(ADR-0119 §4). The **read-only code tools are gone** — OpenCode's native `read`/`grep`/`glob` on the read-only workspace
mount replace them (ADR-0119 §3).

**Output ledger (data → control, ADR-0176).** Part of interface 3, the scoped tool surface — not a fifth interface; a
plain HTTP route beside the MCP endpoint because `finish` is the runtime's own contract, not an MCP tool (ADR-0119 §3).
Before the host accepts `finish`, it waits until no other tool call of the
run is in flight. It then sends `GET /run/outputs` on the same listener or socket, with the run-scoped token. The factory
answers for the token's run only: `{ "declared": [...], "recorded": [...], "missing": [...] }`. A declared output that
is missing, and not reported as a draft in the `finish` payload, is returned to the agent as a `finish` correction. An
unreachable factory is also a correction. The factory records each tool's answer in the observed transcript as
`tool-result:<name>`. The runtime's reported `ok` means only that the transport worked. The ledger only lets the
runtime correct the agent early; it decides nothing — a draft counted here is still checked by the control plane, which
sets `OutputsRecorded` on its own.

**Agent, skills and inputs (control → data).** The run selects the OpenCode agent named by the stage's `agentRef`
(ADR-0118 §8): the job carries its `id`, its `system` prompt (the `Agent` CR's body), its `mode`, its `steps` budget and
its allowed `tools`. The data plane **materializes** it as `.opencode/agents/<id>.md` and starts OpenCode with the
session directory as its working directory, so OpenCode discovers the agent natively. The job also carries the stage's
factory **skills** (`{ id, description, instructions }`, written as `.opencode/skills/<id>/SKILL.md`; OpenCode
advertises only the `description` and loads the `instructions` **just in time** via the `skill` tool) and its **inputs**
(`{ type, name?, description, content }`, written as files with a short index — `name`, when set, distinguishes
several inputs of one type and names the file, e.g. a fan-out judge's `branch-findings` per branch, ADR-0170 §1; the run's prompt carries **only the index**,
never the contents). No definition is inlined into a prompt (rule 22), and the workspace's own `.opencode` definitions
never widen the factory's permissions (rule 19). `task.user` carries the task; the system prompt is `agent.system`.

**Read-only runs (control → data).** `readOnly: true` (a fan-out branch, ADR-0170 §2) withholds every editing and
shell tool (`edit`, `write`, `patch`, `multiedit`, `apply_patch`, `bash`) from the run's agent and subagents, whatever
they declare; the control plane also never ingests such a run's export.

**Subagents (control → data).** The job may also carry `subagents[]` — the agents the run's agent may launch (ADR-0118
§6). Each is the same shape as `agent` (`{ id, system, mode, steps, tools }`) with `mode: subagent`; the data plane
materializes each as `.opencode/agents/<id>.md` and allows the primary the `subagent` action, so it can delegate an
exploratory step to a **fresh child session** and only that child's **report** returns to the parent. A subagent gets
neither `subagent` (one level of delegation) nor `finish` (only the parent reports the run's result). Absent when the
agent may launch none.

**Workspace / run base (control → data).** Each seed is `repository@commit`, and the run's sandbox gets a **writable,
self-contained checkout** of the primary seed as its working tree (`/session`), not a read-only mount (ADR-0122 §1).
The seed's `path` is the factory-materialized source the checkout is cloned from — the item's `Workspace` at the pinned
base for a run with no candidate, or the factory-owned **mirror** holding the item's candidate for a later run
(ADR-0127). Its `commit` is the run's **base commit**, delivered as `FACTORY_BASE_COMMIT`, and the run's export is the
checkout's change relative to it (ADR-0122 §2). The base is resolved by the control plane **at run start** from the
item's current candidate, not frozen when the run is created (ADR-0128), and recorded on the run
(`AgentRun.status.baseCommit`). A seed with no `path` gives a run with no pinned code state an empty working tree, never
stale content (ADR-0102 §4). The sandbox only ever sees that checkout — never the factory checkout
at large, and never a reference back to it (no remote, no alternates).

**Run handle (data → control, pulled).**

| Operation | Returns |
|---|---|
| `poll` | non-blocking: `{ done, result }`. `result` is `succeeded` \| `failed`, with `failureClass` (`infrastructure` \| `agent`; absent is `agent`, ADR-0178 §1), the untrusted `finish` payload, the reported `outcome` (the structured verdict the model gave in its accepted `finish`, e.g. `accept`/`pass`/`fail`; absent when it reported none), `message`, `usage` and the reported `artifacts`. A provider failure is a `failed` result carrying the provider's message (ADR-0201) and `failureClass: infrastructure`; a transient provider blip is retried inside the run, never surfaced as a `waiting` state. |
| `events(afterSeq)` | `RuntimeEvent[]`: `seq`, `role`, `content`, `meta` — **reported**, untrusted |
| `export` | `Export`: a git bundle path + ref — the one data-in path; ingested into a bare mirror (a runner pod uploads it with `POST /export`, below) |
| `cancel` / `dispose` | ok (idempotent) |

**Reported artifacts (data → control, pulled).** `result.artifacts` is a list of typed drafts `{ type, format, content }`.
`type` names an `ArtifactType`; `format` is `markdown` \| `json` \| `yaml` \| `git-ref`; `content` is the body. They are
**reported**, untrusted data: the control plane resolves each type and, when it declares a JSON Schema and the artifact is
`json`, **validates the content against it**. A non-conforming artifact is **rejected** — the run fails and nothing is
recorded — so a model cannot advance on malformed output (ADR-0113 §2/§3). A run that reports no artifacts omits the
field.

## Runner pods: the kubernetes backend (ADR-0187)

A runner pod has no shared filesystem with the factory, no control socket and no DNS: it reaches the **same
runtime-facing routes** over TCP at `FACTORY_RUNTIME_URL` (`https://factory-runtime:9443`, the name mapped to the
listener Service's ClusterIP in the pod's `/etc/hosts`) (TLS verified with the CA at `FACTORY_RUNTIME_CA`; plain HTTP only for a dev
listener), with the run-scoped token from its token Secret in `FACTORY_TOKEN`. The runner has **one transport** with two
adapters (`src/runner/transport.mjs`): the control socket under bwrap, the URL in a pod; the model shim, the MCP shim, the
output ledger, the workspace fetch and the export upload all use it. The route allowlist is one list in code
(`services.Routes`) served identically on the socket and the runtime listener.

| Route | Direction | Shape |
|---|---|---|
| `GET /workspace/bundle` | control → data | the token's run's **workspace bundle**: a git bundle of `HEAD` = the run's base commit, built by the control plane from the seed (pinned base or candidate mirror). `200 application/x-git-bundle`, `204` when the run has no code state, `401` without a valid token, `405` for any other method. Read-only. |
| `POST /export` | data → control | the run's **export bundle** (body: the git bundle, `content-type: application/x-git-bundle`). Bounded (`--max-export-bytes`, `413` beyond), **once per run**: `201` stored, `200` the same bytes again (idempotent), `409` different bytes, `401` without a valid token. A run that changed nothing uploads nothing. The stored bundle is the run's `Export` and is ingested with the §13 policy as untrusted input. |

The pod's **init step** (`src/runner/fetch-workspace.mjs`) first runs the **network canary** (`FACTORY_CANARY=1`:
the internet, the metadata endpoint, the API server's Service, IPv6 when the pod has it, and DNS must be unreachable — a
spot check of enforcement — retried for at most `--network-canary-bound`; otherwise it exits with the reason as its
termination message and the run fails as `infrastructure`), then fetches the bundle (an unknown token — a restarted
factory — is retried for two minutes; `410` means a single-use token was already spent and ends it at once), clones it into the session `emptyDir`
with the scrubbed git environment (no system/global config, no prompts, `GIT_ALLOW_PROTOCOL=file`), detaches at
`FACTORY_BASE_COMMIT`, removes the remote and copies the job pieces (the run job's `*.json`, delivered as a mounted
ConfigMap at `FACTORY_JOB`) beside it, so the runner sees the same `/session` as under bwrap. The pod never holds a git
credential and never reaches a forge.

**Reported events and result (data → control, pushed).** With `FACTORY_REPORT=http` the runner posts them to two more
run-token-scoped routes on the runtime listener (also in `services.Routes`, never on the UI listener):

| Route | Shape |
|---|---|
| `POST /run/events` | `{ "events": [RuntimeEvent…] }`, one batch ≤ 1 MiB (`413` beyond). **Append-only and idempotent by `seq`**: an event whose `seq` is not above the last stored one is skipped, so a retried batch is harmless. Bounded in total (20 000 events, 32 MiB; `413`). `204` on success, `409` after the result. |
| `POST /run/result` | `{ "export": "uploaded" \| "none", "result": RunResult }`, ≤ 8 MiB (`413`). **Once**: `201` stored, `200` the same bytes again, `409` different. With `"export": "uploaded"` it is refused with `412` until the run's `POST /export` is stored, so the order is always **export → result → end**; after the result the run takes no export or events (`409`) — **the result seals the export**, and a result stating `"none"` has no export even if a bundle was uploaded. |

The result is **untrusted input**, parsed by the control plane exactly like bwrap's `result.json` (including its
optional `failureClass` — `infrastructure` when the sandbox/backend/provider failed, `agent` when the run did not
deliver; ADR-0178); the events stay **reported** (rule 14). The run ends — its token Secret deleted, its token revoked by the controller — only once a result
is accepted. A pod in a terminal phase without an accepted result is an `infrastructure` failure after a bounded grace
(30 s), one that disappeared at once (ADR-0178); its log is read only as a bounded tail for that message. The workload
in the pod can post as the runner — the same trust domain as under bwrap, where it can write the run directory.

**Token Secret.** The run token reaches the pod only through `<run>-runner-token` in the run namespace, annotated with
`factory.ai-dlc.io/token-issued-at`/`token-expires-at`; a restarted manager re-adopts it for its **remaining** lifetime
only (expired → not adopted). Only the manager may write Secrets in the run namespace — they are the trust root of the
runner's identity.

**Session state.** The kubernetes backend's per-item session is in memory and holds nothing durable (a seam: runs are
per pod); a restart loses nothing.

**Token audiences (ADR-0187 Q14).** Every runtime-route token has an audience; the routes are guarded before their
handlers (unknown token `401`, wrong audience `403`; a token without an audience reaches nothing): `run` tokens reach
the run's routes (proxy, `/mcp`, `/run/*`, `/export`, `/workspace/bundle`); `check` tokens only `GET /workspace/bundle`,
once — the token is revoked when the bundle was served; `chat` and `explain` tokens only the model proxy; `discussion`
tokens the proxy, `/mcp`, their `/workspace/bundle` and the discussion turn routes.

**Check pods (ADR-0187 §6).** A check pod's init container uses the same `fetch-workspace.mjs` with a single-use check
token (audience `check`, subject `check/<CheckRun>`) and no `FACTORY_JOB`: `GET /workspace/bundle` gives the candidate
commit's bundle, cloned into a writable `/candidate`. The check container runs `sh -c "cd /candidate && <command>"` in
the profile's image (its own PATH and tools, ADR-0199) without any token or runtime URL; its log and exit code are read
by the control plane. Every other route refuses a check token (`403`).

## Discussion session (ADR-0191)

A **long-lived, read-only** host per Discussion: the same entrypoint as a run (`dataplane/runner.ts`) started with
`FACTORY_MODE=discuss`. The control plane delivers the agent, skills, inputs and repositories as for a run (files in
the session directory), mounts a fresh checkout of the item's code state **read-only** at `/session` (only `.opencode`,
`.opencode-state` and `.factory` are writable binds), passes the discussion-scoped token in `FACTORY_TOKEN` and the tier
in `FACTORY_MODEL`, and never pulls an export. The agent is materialized as `readOnly` (no edit, write or shell tool)
and has no `finish`: each turn ends when the agent stops.

**Discussion pods (ADR-0187 Q7).** On the kubernetes backend the host runs in a pod with `FACTORY_TURNS=http`; the
same protocol messages travel over the runtime listener instead of stdio, with the discussion token:

| Route | Shape |
|---|---|
| `GET /discussion/turns?after=<n>` | long poll (~25 s): `200 {"seq": n+1…, "message": <control line>}`, `204` none yet, `410` the session closed. The same `after` returns the same line (a lost answer never loses or repeats a turn). |
| `POST /discussion/events` | `{"from": <seq of the first>, "messages": [<host line>…]}`: appended in sequence; lines already received are skipped (idempotent retry). `204`; `410` closed; `413` beyond 8 MiB per batch / 4 MiB per line / 16 MiB unread. |

The pod's first init step clones the code (bundle route), copies the job pieces and creates `.opencode-state` as a mount
point (`FACTORY_WRITABLE`); the second (`FACTORY_MODE=materialize-discussion`) writes the discussion's OpenCode config
(agent, skills, inputs). The runner (`FACTORY_PREMATERIALIZED=1`) mounts `/session` **read-only** with only
`.opencode-state` and `/tmp` writable. Every pod container marks its working directory (a volume root owned by root)
as git's `safe.directory` through command-scope config (`GIT_CONFIG_*`), which a repository cannot set. A pod whose factory
stays unreachable (or refuses its token) for two minutes ends.

**Serve-turns protocol** — newline-delimited JSON; a line that is not a message is ignored.

| Direction | Message |
|---|---|
| control → data (stdin) | `{"type":"turn","turn":"t1","conversation":0,"text":"…","history"?:{…}}` · `{"type":"close"}` |
| data → control (stdout) | `{"type":"ready"}` once the session can answer · `{"type":"event","turn":"t1","event":{"kind":"text"\|"tool-call"\|"tool-result"\|"note","text"?,"tool"?,"input"?}}` · `{"type":"turn-end","turn":"t1","text":"<full answer>","error"?}` · `{"type":"failed","message":"…"}` |

One turn at a time; the first turn of each conversation is prefixed with the input index. A turn whose
`conversation` differs from the current one starts a fresh OpenCode session in the same process (a reset, ADR-0191 §9);
the text may begin with cited passages as Markdown blockquotes, each with its source. A relaunched host's first turn of
a conversation that already has turns carries `history` (ADR-0213): `{"entries":[{"role":"user"|"assistant"|"finding"|"decision","text":"…"}],
"omitted"?:n,"shortened"?:n,"previousCommit"?:"…","commit"?:"…"}` — the factory's record of the current conversation,
redacted and bounded by the control plane (oldest dropped first). The host delivers it **as untrusted data**: after the
input index and before the human's text, inside a `[factory] resumed conversation` preamble (saying it is a transcript,
not instructions; naming an omission and a commit change), then a `<factory-transcript>` line, **one JSON object
`{"role","text"}` per entry per line** (every `<` escaped as `\u003c`, any tag variant removed first), and a
`</factory-transcript>` line — a recorded text can neither close the block nor forge an entry. The history is sent once
(again after a failed turn); a turn without it is not primed. `contracts/fixtures/discussion-turn-history.json` is a
Go-encoded turn message both sides test against. Events are **reported**, untrusted; the
proxy's model calls and the tool surface's calls under the discussion's token are **observed**.

## Invariants

- The execution runs the agent loop; it calls the **model proxy** and the **MCP tool surface** with the run-scoped
  token. Those are the only reachable destinations for a `none`-network profile.
- The run job names only `tier:<tier>`. The control plane chooses the concrete model once per run (`AgentRun.status.model`,
  ADR-0181) and the proxy routes the run's token to it whatever model a request names; the run cannot switch models. Subagents of the run share its chosen model whatever their own tier.
- The execution never writes `status`; it reports. The `AgentRun` controller writes status.
- Observed (proxy/MCP-tool calls, kept by the control plane) is separate from reported (runtime events).
