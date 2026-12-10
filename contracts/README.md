# Contracts

The **boundary contract** between the control plane (Go) and the data plane (TypeScript). A change to an interface here
is a change to both planes and to the fakes on both sides.

There are exactly **four interfaces** (ADR-0080 §1, ADR-0099):

| Interface | Direction | Owner | Document |
|---|---|---|---|
| Run job API (session + run) | control → data | data plane | [`runtime-session.md`](runtime-session.md) |
| Model proxy | data → control | control plane | (M1) |
| Scoped tool surface | data → control | control plane | (M1) |
| Export contract | data → control | data plane produces, control plane ingests | [`runtime-session.md`](runtime-session.md) |

The protocol is versioned (`RUNTIME_PROTOCOL`); a party that does not know the version refuses the request rather than
guessing.

## Rules

1. **The data plane has no authority** (AGENT.md rule 19): it never writes `status`, never holds a long-lived secret,
   never decides a gate.
2. **Push for lifecycle, pull for results.** The control plane pushes session commands and run starts; it pulls events,
   the result and the export.
3. **Idempotent commands.** Create/start/suspend/resume/dispose are safe to replay; the data plane keys on the
   deterministic run name.
4. **Secrets are out of band.** Run-scoped tokens are delivered beside the job, never inside it.
5. **Everything is recorded.** The control plane keeps its own **observed** record (proxy, tool surface); the data
   plane's events are **reported** and untrusted.
