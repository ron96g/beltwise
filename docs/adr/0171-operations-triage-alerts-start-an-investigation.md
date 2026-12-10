# ADR-0171: Operations triage — alerts start a read-only investigation

- **Status:** Accepted (design; implemented as items O1 and O2 — see §9)
- **Date:** 2026-12-01
- **Builds on:** ADR-0003 (the factory loop: monitor → feedback), ADR-0065 (monitor planned), ADR-0167 (release
  rollout, `DeploymentTarget`), ADR-0161/0164 (watch gates, settle window), ADR-0157 (produced inputs), ADR-0119
  (the tool surface speaks MCP; `ToolServer`), ADR-0116 §5 (C3 deferred until a consumer exists), rules 7, 8, 14, 16,
  18, 19

## Context

The factory reviews (`pr-review`), implements (`factory-plan`) and will prepare deployments (`release-rollout`,
ADR-0167). After a release is running, nothing connects production back to the factory: the `monitoring-feedback`
source (`type: internal`) and the glossary's **monitor** phase were reserved for this and never built. When something
goes wrong after a deploy — or at any time — the factory should **notice and investigate**: correlate the symptoms
with recent releases and changes, gather evidence, and hand a human a triage report. It must **not** remediate
(no rollback, no config change, no restart).

## Decision

### 1. Two triggers, one alert pipeline

```mermaid
flowchart LR
  GA[Grafana Alerting / Alertmanager<br/>webhook contact point] -->|POST, HMAC| IN[factory ingress listener]
  IN --> AS[alert source connector<br/>group · dedupe · settle]
  AS -->|labels match a DeploymentTarget<br/>in its observe window| REL[release-rollout item<br/>observe stage → triage round]
  AS -->|otherwise| INC[incident-triage item<br/>one per alert group]
  REL --> TR[triage: read-only investigation]
  INC --> TR
  TR --> G{human gate}
  G -->|follow-up| FU[factory-plan item or issue<br/>triage as its signal]
  G -->|close| D[Done]
```

- **Alerts are pushed**, not polled: Grafana Alerting (webhook contact point) or Alertmanager posts to the factory.
  Grafana's alert rules stay the single source of truth for "something is wrong"; the factory never evaluates
  health queries itself.
- **Routing by labels:** an alert whose labels match a `DeploymentTarget`'s selector (§5) while that target's release
  item is in its **observe** window goes to **that release item** (triage on the release, with the release as
  context). Every other alert group becomes or updates an **`incident-triage` item**.

### 2. The ingress listener (inbound webhooks)

- A **third listener**, separate from the UI listener (human-facing, SEC-15/16) and the runtime-facing listener: it
  accepts only `POST /hooks/sources/{source}` for Sources whose `sync.mode` is `webhook`.
- Every request is authenticated with the Source's `connection.secretRef` (ADR-0132): an HMAC signature header or a
  bearer token, per the connector; unauthenticated or unknown-source requests are refused without detail. Bodies are
  bounded, rate-limited per source, and treated as **untrusted data**.
- The listener only **writes WorkItem `spec`** through the source's connector (like sync, rule 5); it never decides,
  approves or moves an item. It can be exposed through an Ingress on its own; the UI listener stays loopback/internal.

### 3. The alert source

A registered source type `alertmanager` (Alertmanager's webhook payload, which Grafana's webhook contact point also
sends) maps notifications to items:

- **One item per alert group** (the payload's `groupKey`, hashed into the external id). A re-notification of the same
  group **updates** the item — occurrences, latest labels/annotations, `startsAt`/`endsAt` — into a typed
  `spec.alerts` (sync writes spec), never a second item.
- **Settle window:** the item's first stage waits (watch gate, ADR-0164 mechanics; default 2 minutes, configurable)
  so flapping or a burst of related alerts becomes one triage.
- **Resolved before triage:** if the group resolves within the settle window, the item ends as **Closed —
  resolved before triage** (no agent run, no cost). Resolved during triage: triage continues and records it.
- A closed item's group firing again later starts a **new** item that links the previous one.

### 4. The `incident-triage` workflow

```mermaid
flowchart LR
  S[settle<br/>watch gate] --> T[triage<br/>sre agent · incident-triage skill]
  T --> G{triage-review<br/>human gate}
  G -->|follow-up| P[publish: create factory-plan item / issue]
  G -->|close| D[Done]
  G -->|reject + reason| T
```

- **Inputs (produced, ADR-0157):** `signal` (the alert group: rule, labels, annotations, values, occurrences, panel and
  runbook links), `alert-context` (the rule definition and its query, the group's history), `recent-changes`
  (releases, rollout items, merged factory PRs and items for the matching services in a lookback window — from the
  factory's own records, not guessed).
- **Telemetry:** the triage agent queries metrics, logs and traces through **Grafana's official MCP server**,
  presented as a `ToolServer` (§6), with read-only tools only.
- **Output:** a typed `incident-triage` artifact (json, schema): `summary`, `impact` (who/what, since when),
  `timeline`, `suspectedChange` (release / PR / item refs with confidence, or `none`), `evidence[]` (the query, the
  datasource, the observed values or log lines — bounded, redacted), `hypotheses[]` with confidence and how to confirm,
  `recommendations[]` (text only — e.g. "consider rolling back release vX", "open an issue to fix Y"), `followUp?` (a
  proposed factory-plan item: title, description, repository). Mermaid timelines are allowed (C22 parses them).
- **No remediation:** the agent has no write tools of any kind beyond `publish_artifact`; recommendations are words.
- **Human gate:** close (resolved / noise / known issue, with a reason), or accept the follow-up, which a registered
  publish effect turns into a **new `factory-plan` WorkItem** (source `monitoring-feedback`, the triage report as its
  `signal`) or an issue in the configured tracker (ADR-0066). Reject with a reason re-runs the triage.

### 5. The observe phase on release items (the "durable" item)

`release-rollout` (ADR-0167) no longer ends when its merge request is merged: it enters an **`observe`** stage for the
`DeploymentTarget`'s bake window (`spec.observe.window`, e.g. `24h`) with an `alertSelector` (label matchers that
identify its services in its environment):

- While in observe, alerts matching the selector are routed to the release item (§1); each settled burst starts one
  **triage round on the release item** — same triage step, same gate, plus the release's own context (its diff, image
  changes, carried PRs and items) as inputs.
- The window ends without alerts → **Done**. Alerts after the window go to incident items again (whose
  `recent-changes` still names the release).
- The item is "durable" only in this bounded sense: it watches for a declared window, reconciled by the watch gate
  (no process waits, rule 6).

### 6. `ToolServer` — the first consumer (C3)

This ADR gives `ToolServer` its first consumer, so C3 is done here: a **fully-typed definition CRD** (rule 22):

- `spec.transport: http` with `spec.url` (an MCP server reachable from the control plane — e.g. a `mcp-grafana`
  deployment in the cluster) and `spec.secretRef` (a read-only Grafana service-account token);
- `spec.tools.allow[]` — the tools a run may call (read-only queries: metrics, logs, traces, dashboards, alert rules);
  anything else is refused;
- agents reference it with `toolServerRefs` (ADR-0119): the control plane **proxies** the run's MCP calls to the server
  through the run-scoped tool surface, injecting the token (never in the sandbox, rule 16/19), enforcing the allowlist,
  bounding responses, and recording every call in the observed transcript (rule 14).

### 7. Security

- Alert payloads, labels, annotations and every telemetry result are **untrusted data** (prompt injection via log
  lines is expected); they are delivered as input files and tool results, never as instructions.
- The Grafana token is read-only and scoped; the factory never holds a write-capable telemetry credential.
- The ingress listener is authenticated per source, bounded and rate-limited, and has no read or decide routes.

### 8. Console

Incident items show the alert group (state firing/resolved, occurrences, links to the panel and runbook), the triage
report through the renderer registry (timeline, evidence with the queries, suspected change linked to the release/PR/
item), and a release item in observe shows its window and any triage rounds.

### 9. Sequencing

- **O1 — incident triage:** the ingress listener, the `alertmanager` source with grouping/settle/resolve, the
  `incident-triage` workflow, ArtifactTypes and an `sre` agent + skill, `ToolServer` (C3) with the Grafana MCP proxy,
  the follow-up publish effect, console. Independent of R1.
- **O2 — observe phase:** the `DeploymentTarget` `observe {window, alertSelector}` fields, label routing to release
  items, triage rounds on the release. After R1.

## Consequences

- Production problems reach the factory as items with evidence, correlated with what the factory shipped; humans
  decide every action.
- The factory gains an inbound surface (the ingress listener) and its first external tool server; both are scoped,
  authenticated and recorded.
- Grafana's alert rules decide when to investigate; poorly tuned rules mean noisy triage — settle windows, grouping
  and "resolved before triage" limit the cost.
- No remediation: rollback stays a human action (or a later, separate ADR).
