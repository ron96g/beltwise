# ADR-0204: Toolchain images extend the runner image

- **Status:** Accepted (2026-12-07)
- **Date:** 2026-12-07
- **Builds on:** ADR-0199 (on kubernetes a profile's tools come from its image), ADR-0187 §2 (the runner image),
  ADR-0154 (declared tools), ADR-0195 (definitions live in the manifests repository)

## Context

ADR-0199 makes a profile's `image` carry its declared tools on the `kubernetes` backend, and leaves building those
images to the operator. In practice the profiles named stock images (`golang:1.26-bookworm`, `node:22-bookworm`,
`python:3.12-bookworm`) that carry none of the declared tools: `go-build` declared `gotestsum` and `codespell`, the
evidence header said `tools=image`, and every `make test` check failed with `gotestsum: command not found` (exit 127),
burning the Unit's attempts on a defect of the environment. A stock image also lacks what the check pod's own steps
need (the runner, `git`), so every profile pulled two unrelated images.

## Decision

1. **One base, one image per toolchain.** The runner image (`dataplane/Dockerfile`, `factory-runner`) stays the base:
   node, git, ripgrep and the runner. Each toolchain is an image **extending** it in `dataplane/images/<toolchain>/`
   (`FROM ${BASE_IMAGE}`), named `<runner repo>-<toolchain>:<tag>`:
   - `go` — Go (from the pinned `golang` image), make, gcc (cgo, `-race`), `gotestsum`, `codespell`;
   - `node` — make, g++, python3 for native modules (node and npm come from the base);
   - `python` — Python 3 with pyyaml and jsonschema, make, `yamlfmt`.
2. **A tool a profile declares is added to its toolchain image**, at the version the profile declares; the image is the
   contract ADR-0199 §1 relies on. Profiles name these images (`go-build` → `factory-runner-go`, `node-build` →
   `factory-runner-node`, `manifests` → `factory-runner-python`) — a change in the manifests repository (ADR-0195).
3. Built with `make toolchain-images` (after `runner-image`) and loaded into kind with `make kind-load-toolchains`
   (part of `make kind-up`). Every image runs as uid 65532.

## Consequences

- The declared tools are actually present; one base layer is shared by every check and run pod on a node.
- Adding a tool is two edits (the profile's declaration, the toolchain Dockerfile); the factory still does not probe the
  image (ADR-0199 §4), so a forgotten tool fails the check with exit 127.
- Language toolchains follow the base's Debian release (Python 3.11 from bookworm rather than 3.12; node from the base's
  pin rather than 22). A repository needing another version gets its own toolchain image.
