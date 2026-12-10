# ADR-0118: Context, skills and agents load through OpenCode, just in time

- **Status:** Accepted
- **Date:** 2026-11-28
- **Extends:** ADR-0117 (the real planning workflow), ADR-0115/0116 (definition CRDs), ADR-0080 (the run job)
- **Supersedes in part:** ADR-0117 §2 (the run job delivering a factory-assembled prompt)

## Context

The v1 reference assembled the **entire prompt itself** — the agent body, **every** skill body, the repository
instructions, a hand-written tool guide and **every** input artifact — and handed it to OpenCode as `system`/`prompt`
(ADR-0060 §2, "OpenCode loads no project configuration"). That is a large, mostly-unused prompt, and it re-implements
machinery OpenCode already has. OpenCode V2 offers, natively:

- **Agents** — `.opencode/agents/<id>.md` (or the `agents` config): a **system prompt** (the body) plus `model`,
  `permissions`, `steps` and `mode` (`primary`/`subagent`/`all`). A **subagent** runs with **fresh context** in a child
  session and reports back to its parent.
- **Skills** — `SKILL.md`: **progressive disclosure**. At every model step OpenCode advertises only the skill's **id,
  name and description**; the **body** is added to the conversation only when the model calls the `skill` tool, along
  with the skill's base directory and a sample of up to ten supporting file paths (whose contents are read on demand).
- **Instructions** — `AGENTS.md`/`CLAUDE.md` load natively, including nested files **discovered as the agent explores**
  the project.
- **Tools** — `read`/`grep`/`glob`/`shell`: files are read **just in time**, never prefilled.

## Decision

M16 uses OpenCode's native loading; the factory stops assembling prompts.

### 1. `Agent` and `Skill` are definition CRDs, materialized as OpenCode config

(rule 22) The control plane resolves the `Agent` and `Skill` CRs and **writes them into the sandbox as OpenCode
configuration** — `.opencode/agents/<id>.md` and `.opencode/skills/<id>/SKILL.md` (with any supporting files) — in a
**factory-owned** location. OpenCode discovers and loads them natively; the factory never inlines a definition into a
prompt.

### 2. The agent's system prompt is the `Agent` CR's body

The run selects the OpenCode agent named by the stage's `agentRef`. Its `mode`, `permissions` and `steps` are set by the
factory; its `model` is resolved through the `ModelProvider` (rule 17, the proxy). The agent's system prompt is the
`Agent` CR's body — no factory-written wrapper.

### 3. Skills load just in time (progressive disclosure)

The factory **never** puts a skill body in the prompt. OpenCode advertises each permitted skill by **id + name +
description**; the model loads a skill's instructions with the `skill` tool when it needs them, and reads the skill's
supporting files on demand.

### 4. Inputs are readable resources, not prompt text

The stage's input artifacts are written into the session as **files** (e.g. `.factory/inputs/<type>.json`) with a short
**manifest** (path + one line each). The run's prompt carries only that index and the task; the agent reads the
artifacts it needs with `read`/`grep`/`glob`. **No artifact content is prefilled.**

### 5. Repository context loads natively

`AGENTS.md`/`CLAUDE.md` in the workspace is loaded by OpenCode, including nested files discovered as the agent explores.
It is project guidance, not authority (rule 19).

### 6. Subagents isolate context

An exploratory step (research, review) uses an OpenCode **subagent**, so the work happens in a fresh child session and
only its report returns to the parent — the main context stays small. **Implemented** (M16 follow-up, AC-M16-7):

- The `Agent` definition CRD carries **`spec.mode`** (`primary` default / `subagent` / `all`). The data-plane run job
  type already had a `mode`; the CRD did not, so it was **added** (the field is projected by `tools/definitions.py`).
- A run delivers the agents it may launch: the run job carries **`subagents[]`** (each `{ id, system, mode, steps,
  tools }`), resolved from the namespace's `subagent`/`all` Agent definitions (except the selected agent). The data plane
  materializes each as `.opencode/agents/<id>.md` with `mode: subagent` and allows the primary the **`subagent`**
  action; a subagent gets neither `subagent` (one level of delegation) nor `finish` (only the parent reports the run's
  result). The subagents' skills are unioned into the run's delivered skills.
- The factory's genuinely exploratory agents are marked **`mode: all`** (`code-researcher`, `reviewer`) so they remain
  usable as stage agents *and* launchable as subagents.

**MVP launchable set.** The MVP delivers **every `subagent`/`all` Agent definition in the namespace** to a run, so any
primary may launch any subagent-capable agent. The authored `delegates` field (the v1 "sub-agents it can delegate to")
remains **deferred** and is the future **narrowing seam**: a later increment can deliver only the agents a primary's
`delegates` names.

**Verified.** The real embedded `@opencode/sdk` registers the `subagent` tool
(`core/dist/tool/plugin/subagent.js`, `opencode.tool.subagent`) and its permission check is
`permission.assert({ action: "subagent", resources: [agent.id] })`; the real host launches a materialized `mode:
subagent` child inside bwrap (`TestAC_M16_7_SubagentIsolationInBwrap`), the child's report returns to the parent, and
the parent's prompt never carries the child's context.

### 7. The factory keeps control

The model goes through the factory proxy with a run-scoped token (rules 16/17). The agent's `permissions` and tool set
are set by the factory's configuration, which is **authoritative** — the **workspace cannot grant itself permissions**
(the workspace's own `.opencode` agent definitions are not trusted to widen access; the factory's config has the last
word). No secret enters the sandbox.

### 8. The run job contract (interface 1)

The control plane **delivers** the agent, its skills and its inputs; the data plane **materializes** them as OpenCode
configuration in the session directory and runs OpenCode there (the control plane never writes into the sandbox — the
data plane owns it, rule 19). The run job carries:

- **`agent`** — the OpenCode agent to select: its `id`, its `system` prompt (the `Agent` CR body), its `mode`
  (`primary`/`subagent`/`all`), its `steps` budget, and its allowed `tools`. The data plane writes
  `.opencode/agents/<id>.md` so OpenCode discovers the agent natively. (`Task.system` is superseded by `agent.system`.)
- **`subagents[]`** — the agents the run's agent may launch (ADR-0118 §6), each the same shape as `agent` with
  `mode: subagent`, written as `.opencode/agents/<id>.md`. The primary is allowed the `subagent` action; absent when the
  agent may launch none.
- **`skills[]`** — each `{ id, description, instructions }`, written as `.opencode/skills/<id>/SKILL.md`; only the
  `description` is advertised, the `instructions` load via the `skill` tool.
- **`inputs[]`** — each `{ type, description, content }`, written as files under the session's input directory with a
  short `index.json`; the run's user prompt carries **only the index** (the task + the index), never the contents.
- **`model.name`** — the requested **tier** as `tier:<tier>`; the proxy resolves it to a concrete model (rule 17).

The data plane starts OpenCode with the session directory as its working directory, so OpenCode discovers the
materialized agent and skills, loads `AGENTS.md` natively, and reads the inputs on demand. The workspace's own
`.opencode` definitions never widen the factory's permissions (ADR-0118 §7).

## Consequences

- The prompt shrinks to **the agent's body + the task + an input index**: skills, artifacts and repository guidance
  arrive on demand.
- Context is bounded and relevant — the agent loads what it needs, when it needs it, and a subagent's exploration never
  pollutes the parent.
- Less custom logic: the factory writes definitions as OpenCode config and lets OpenCode load them.
- The factory still decides the model, the tools and the permissions (rule 19 — the data plane has no authority).

## Alternatives considered

- **Keep assembling the whole prompt (v1).** Rejected: large, duplicated, and it fights OpenCode's design.
- **Inline skill bodies in the prompt.** Rejected: progressive disclosure exists exactly to avoid this.
- **Let the workspace's `.opencode` config define agents or permissions.** Rejected: the workspace is workload-controlled
  (rule 19); the factory's configuration is authoritative.
