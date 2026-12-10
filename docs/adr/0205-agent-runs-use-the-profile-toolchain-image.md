# ADR-0205: Agent runs use the profile's toolchain image

- **Status:** Accepted (2026-12-07, implemented by K5)
- **Date:** 2026-12-07
- **Amends:** ADR-0199 (Consequences: "agent runs are unaffected … a profile-image runner is a later question"),
  ADR-0203 §4 (agent runs do not mount the shared cache)
- **Builds on:** ADR-0204 (toolchain images extend the runner image), ADR-0116 §3 (the resolved profile travels with
  the run), ADR-0187 §5/§7, ADR-0198 (isolation), rules 13, 17, 18

## Context

On the `kubernetes` backend every runner pod used `--runner-image` (node, git, the runner — no Go). An implementer agent
could not compile or test its Unit: it published `unit-result` outcome `partial` ("go/make missing in sandbox"), and the
Unit never became ready although its readiness checks passed. Checks already run in the profile's image (ADR-0199), and
since ADR-0204 every toolchain image is built FROM the runner image, so it contains the runner.

## Decision

1. **The runner container runs in the profile's image** when the resolved SandboxProfile names one, else in
   `--runner-image`. The workspace init container keeps the runner image (it only fetches the bundle). No typed opt-in:
   the profiles' images are the ADR-0204 toolchain images, and an opt-in field would be a second switch for the same
   fact. A profile image **not** built FROM the runner image cannot run an agent; such a pod ends without a result and
   the run fails as `infrastructure` with a message naming the image and ADR-0204 (never a silent wait — the pod's TTL
   deadline bounds an image that cannot even be pulled).
2. **Runs still have no network.** The runner pod's NetworkPolicy and env are unchanged; no egress proxy (ADR-0202 is
   for checks only). The profile's env (e.g. `GOTOOLCHAIN`, `GOFLAGS`, `GOPROXY=off`) applies as before (the runner
   copies it from `profile.json`), so offline builds are the operator's profile choice.
3. **Caches in runs (amends ADR-0203 §4).** With `--cache-mode=pvc` the run mounts the profile's shared claim
   **read-only** at `/cache` (runner container only) and a `readOnly` cache's env points at `/cache/<name>` — the
   modules the checks downloaded are there for an offline build. A cache with the new optional typed field
   `runAccess: scratch` gets a fresh writable per-pod `emptyDir` at `/scratch/<name>` instead (Go's `GOCACHE` must be
   writable). Without a claim (emptyDir mode, or the claim unusable) every cache is a writable per-pod emptyDir — a run
   never fails because a cache cannot be shared, and **a run never writes the shared claim**. `HOME`/`/tmp` stay
   writable emptyDirs. A profile env var of the same name as a cache env overrides it (the runner applies the profile
   env last) — the operator's choice.
4. **Recorded.** The backend reports the image (`runtime.ImageReporter`, optional, ISP), also after a manager restart
   reattaches to the pod; the controller writes it to `AgentRun.status.image` when the run starts.
5. **Discussions are unchanged**: they are read-only, have no shell tool, and gain nothing from a toolchain. bwrap is
   unchanged (its sandbox already binds the host toolchain, ADR-0126).

## Consequences

- The implementer can `go build`/`go test` inside its run; with `scratch` GOCACHE and the read-only module cache a build
  needs no network.
- Runner pods pull larger images; the toolchain images are loaded into kind (`make kind-load-toolchains`).
- On ReadWriteOnce claims a run must land on the checks' node to mount the claim (single-node kind: always).

## Alternatives

- **A typed `runImage` opt-in on the profile** — rejected: ADR-0204 already makes every profile image a runner image.
- **Mount the claim writable in runs** — rejected: an agent could poison the cache the checks trust.
- **Copy-on-write overlay of the cache** — rejected for the MVP (needs privileges or a fuse driver).
