# ADR-0199: On the kubernetes backend, a profile's tools come from its image

- **Status:** Accepted (2026-12-06, implemented in K1); agent runs amended by ADR-0205
- **Date:** 2026-12-05
- **Amends:** ADR-0154 (sandbox profiles provide their declared tools) for the `kubernetes` backend only
- **Builds on:** ADR-0187 (Kubernetes data plane, §6/§7, Resolved question 13), ADR-0151 (checks can build), ADR-0116
  (`SandboxProfile`), rules 18, 22

## Context

ADR-0154 provisions a profile's declared tools on demand: an installer (`goInstall`, `command`) runs inside a sandbox of
the profile, writes into a per-profile toolchain cache on the host, and the cache is mounted read-only at
`/factory-tools` with `/factory-tools/bin` first on PATH. That fits `bwrap` on one host: the cache is a directory, the
installer may use the profile's network.

On the `kubernetes` backend (ADR-0187) a check runs as a pod. Check pods get network `none` until NetworkPolicy
enforcement exists, so installers that download (`go install`) cannot work there; caches are per-pod `emptyDir`s until
an RWX storage class is configured, so a provisioned tool would be lost with the pod and reinstalled for every check.
A container image is the platform's way to ship a toolchain: built once, pulled by digest, cached by the node.

## Decision

1. On the `kubernetes` backend, a SandboxProfile's declared `tools` are **expected in the profile's `image`**. The check
   container runs in that image with the image's own `PATH`; the installer registry and the `/factory-tools` cache are
   **not used** (no mount, no PATH entry), and no `ToolFailure` is reported for that reason.
2. A profile that declares tools but **no image of its own** runs in the runner image, which carries none of them: its
   tools are reported **not provisioned**, with the reason "declare an image that contains the tools", so a failing
   check is an infrastructure failure the operator can fix (ADR-0156 failure classes), never a silent pass.
3. The evidence header states where the tools come from: `=== toolchain: tools=image (<names> from <image>) ===`, or
   `FAILED <names>: the profile declares no image that contains them`.
4. The factory does **not** verify that the image actually contains each declared `provides` path (that would need a
   probe in the image). A declared tool missing from the image is **not** reported as a ToolFailure: the check simply
   fails under the image named in the evidence header (typically `sh: <tool>: not found`, exit 127), with failure class
   `check`, like any other failing command.
5. `bwrap` is unchanged: ADR-0154 still applies there.
6. **A regression against ADR-0151, deferred:** the per-profile **shared cache** does not exist on kubernetes: each check pod gets its caches as per-pod
   `emptyDir`s, so nothing is shared across checks of a profile (the evidence says `emptyDir, not shared`); sharing
   needs an RWX storage class (EFS on EKS) — ADR-0187 Resolved question 13.

## Consequences

- Toolchains on the cluster are built and versioned as images (the operator's responsibility), reproducible and cached by
  the node; no per-check installs, no network needed in check pods.
- A profile meant for both backends declares an `image` and its `tools`; on `bwrap` the tools are provisioned, on
  `kubernetes` they come from the image.
- Agent runs are unaffected: runner pods use the data-plane image (K1); a profile-image runner is a later question.

## Alternatives

- **Provision in an init container of the profile into an emptyDir** — reinstalls per check and needs network; rejected
  until NetworkPolicy and RWX exist.
- **Probe the image for each `provides` path** — more honest, but a second container start per check; deferred.
