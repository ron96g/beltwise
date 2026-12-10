# ADR-0154: Sandbox profiles provide their declared tools

- **Status:** Accepted
- **Amended by:** ADR-0199 (on the kubernetes backend the tools come from the profile's image)
- **Date:** 2026-11-30
- **Implements for v2:** ADR-0088 (the toolchain cache), reshaped; **builds on** ADR-0151 (profile caches, `backend.Apply`)

## Context

On `spectre-…-moiqe` the `controlplane/unit-tests` readiness check failed with `gotestsum: command not found`. The
`go-build` profile declares `tools` (ADR-0088: `gotestsum` via `goInstall`, `codespell` via a `command`), and v2
resolves them — but nothing installed them or put them on PATH, for checks or runs.

## Decision

1. **A per-profile toolchain cache** at `--cache-root/<profile>/tools`, mounted at `/factory-tools` **read-only** in
   every check and agent run of the profile, with `/factory-tools/bin` first on PATH — through the shared
   `backend.Apply` mapping, so checks and runs never diverge.
2. **Provisioning through a registry of installers** (rule 4, `backend.RegisterInstaller`): `goInstall`
   (`go install <module>@<version>`, `with.module` validated) and `command` (the declared `with.command`). An installer
   runs **inside a sandbox of the profile** — its env, caches and network as for its checks (shared network only when
   the profile allows it), with the cache mounted writable only then and `GOBIN=/factory-tools/bin` — never on the host
   (rule 18). Its output is kept in `tools/.logs/<tool>.log`.
3. **Idempotent and serialized.** A tool is provided when its `provides` path exists **and** the recorded hash of its
   declaration (type, provides, with) matches (`tools/.factory-tools.json`), so a changed version reinstalls. One
   profile provisions at a time (a lock; the manager is a single leader-elected writer).
4. **On demand, not at start.** Profiles are CRs resolved per check/run and may change at any time; installing at
   manager start would provision profiles nothing uses and need the network at boot. The first check or run of a
   profile pays once; later ones find the tools.
5. **Failures are reported, never faked.** A tool that cannot be provisioned is listed `FAILED <tool>: <reason>` in the
   check's evidence header (`=== toolchain: tools=…; FAILED … ===`); a check that then fails says so in its CheckRun
   message ("check failed; tool codespell could not be provisioned: …"). The check still runs — other tools may be all
   it needs. `codespell`'s `uv tool install` works only when `uv` exists in the sandbox; otherwise it fails clearly.
6. `tools/validate.py` checks each declared tool: a name and `provides`, a known installer type and its payload.

## Consequences

- `make test` finds `gotestsum` in checks and runs of `go-build`.
- The first check of a profile after a tool change is slower (it installs).
