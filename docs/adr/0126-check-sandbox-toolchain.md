# ADR-0126: The check sandbox gets the repository's toolchain

- **Status:** Accepted
- **Date:** 2026-11-29
- **Extends:** ADR-0103 (checks and gate evidence), ADR-0116 (sandbox profiles), ADR-0080 (the agent runtime boundary),
  ADR-0088 (toolchain provisioning)

## Context

A check runs the repository's own command against the candidate commit in a factory-controlled sandbox (ADR-0103 §2,
ADR-0080 §6). Live, running the full `factory-plan` workflow, a Unit's readiness check (`factory-demo/test` =
`node --test`) **failed** with `exitCode 127, "sh: 1: node: not found"`.

The check sandbox and the run sandbox had drifted apart:

- the **run** sandbox (the `bwrap` provider) puts the node binary's directory on `PATH` and binds the node toolchain
  read-only, and the data plane applies the resolved `SandboxProfile`'s plain `env` (ADR-0116 §3) to the run;
- the **check** sandbox (`checks.BwrapExecutor`) hardcoded `Env: {"PATH": "/usr/bin:/bin"}` and bound nothing, so the
  repository's commands had **no language runtime** and the profile's `env` never reached a check.

The result: any check that needs the repository's toolchain — `node --test`, `go test`, `npm`, `npx` — failed with 127,
even though ADR-0080 §6 provisions the check runtime "with the profile's resources". The check could not run the very
command the repository declares.

## Decision

### 1. The check sandbox carries the same toolchain the run sandbox does

`checks.BwrapExecutor` gets the node binary path and its binds (the composition root's `--node`, exactly as the `bwrap`
run provider uses them): the node binary's directory joins `PATH` and its toolchain prefix is bound **read-only** into
the sandbox. A check now finds the repository's language runtime — it would have failed with 127 before.

### 2. A check applies the repository's resolved `SandboxProfile` `env`

The `CheckRun` controller resolves the repository's `sandboxRef` to a `SandboxProfile` CR (ADR-0116 §3) and passes its
plain `env` into the check (the `checks.Request`). A declared `sandboxRef` that cannot be resolved **fails the check**
rather than silently running it without the toolchain — the same posture the session takes for a run (ADR-0116 §3). The
values are plain, non-secret (`ADR-0033`); no secret enters the sandbox (rule 16).

### 3. The guarantees are unchanged

The check still runs from the factory-owned mirror at the candidate commit, inside the sandbox, with no network (rules
16/18, ADR-0080 §7); the candidate stays **read-only** (ADR-0080 §6) and the toolchain binds are read-only too.

### 4. Wiring is in the composition root

`selectCheckExecutor` receives the node path and builds the executor with the node and its binds, sharing one
`resolveNode` helper with `selectProvider` (rule 3).

## Consequences

- A check can run the repository's declared command, whatever language runtime it needs; the readiness check passes and
  the item advances past `implement`.
- The check sandbox and the run sandbox resolve their toolchain the same way (the node path, the profile's `env`), so
  they do not drift again.
- `SandboxProfile.spec.tools` (ADR-0088) is **not** yet provisioned into either sandbox — the run sandbox does not
  provision it either — so this ADR binds the node toolchain and the profile's `env`, not the profile's declared tools.

## Alternatives considered

- **Hardcode a wider `PATH` (e.g. the host's `PATH`).** Rejected: it leaks the host's toolchain into the sandbox and is
  not the resolved profile; the run sandbox binds a specific toolchain and so should the check.
- **Run the check in the run's workspace.** Rejected: the workspace is agent-writable and is not the reviewed commit
  (ADR-0061 §2, ADR-0103).
- **Leave the profile's `env` out and only fix `PATH`.** Rejected: a repository whose commands need a profile value
  (`GOTOOLCHAIN`, `GOPROXY`, …) would still fail; the profile is the toolchain definition (ADR-0080 §6, ADR-0116 §3).
