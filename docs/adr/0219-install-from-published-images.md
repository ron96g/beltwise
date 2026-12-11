# ADR-0219: Install from the published images, no clone required

- **Status:** Accepted
- **Date:** 2026-12-11
- **Builds on:** ADR-0217 (conventional commits and semantic-release — publishes the GHCR images), ADR-0215 (public
  quickstart examples), ADR-0187/ADR-0205 (the kubernetes data-plane backend; a run uses its sandbox profile's image)

## Context

ADR-0217 made `images.yml` publish `ghcr.io/ron96g/beltwise-{manager,runner,console}` (and the ADR-0204 toolchain
images) on every push to `main`/`next` and on a release. `install.sh` still built every image from a full git
checkout (`make kind-up`'s `kind-load-*` targets), which the install.sh comment above the strict-apply check called
out as temporary ("intentional until versioned images are published") — that is now the case. Two more defects
compounded it:

1. The quickstart's `read-only` `SandboxProfile` named a stock `docker.io/library/node:22-bookworm` image. ADR-0205
   made an agent run on the kubernetes backend run in its profile's image directly, and that image must be built
   `FROM` the runner image to contain the factory runner at all — a stock image never does, so the example agent run
   could never actually start on the backend `./install.sh` deploys.
2. ADR-0187/K1 made the console a sidecar of the manager, served at `:7890` with nothing further to start. `install.sh`
   had not been updated since: it still ended by `exec`ing the dev-only `kind-console` target (a foreground Next.js
   dev server on `:3000`, needing Node and npm) and told the user to open `:3000` — redundant with the sidecar already
   serving the real console, and the reason Node/npm appeared to be required at all.

## Decision

1. **`install.sh` installs from the published GHCR images and never builds.** A new kustomize overlay,
   `controlplane/config/release` (`resources: [../kind]`, `images:` retargeting `factory-manager`/`factory-ui` to
   `ghcr.io/ron96g/beltwise-{manager,console}`), is what it applies. The runner pods' image is carried the same way the
   rest of the resolved profile travels (ADR-0116 §3): a `RUNNER_IMAGE` env var on the manager container, referenced
   from `--runner-image=$(RUNNER_IMAGE)` (Kubernetes expands `$(VAR)` in `args`) so an overlay can retag it with a
   strategic-merge patch keyed by the env var's name — no JSON6902 index to track. `make kind-up` (building from the
   checkout) is unchanged, for contributors; a new `make kind-up-release IMAGE_TAG=<tag>` mirrors `install.sh` for
   local testing.
2. **No git clone is required.** `install.sh` is a single self-sufficient file: fetched with `curl` and run, it detects
   whether it is running from a checkout (`controlplane/hack/kind/cluster.sh` present) and, if not, fetches that one
   script and `up.sh` from `raw.githubusercontent.com` at the requested ref, then points them at the GitHub-hosted
   kustomize bases (`github.com/ron96g/beltwise/controlplane/config/release?ref=<ref>`,
   `.../examples/quickstart?ref=<ref>`) that `kubectl`'s own kustomize already fetches directly (proven against the
   live repository). `hack/kind/up.sh` takes the kustomize directories to build as `FACTORY_KUSTOMIZE_DIR`/
   `FACTORY_RUNS_DIR` (default `config/kind`/`config/runs`, unchanged for `make kind-up`) instead of hardcoding them,
   and falls back to `kubectl apply -k` when no standalone `kustomize` binary is present, so the installer needs no
   extra binary either. `cluster.sh` was already self-contained. `install.sh --version <tag>` selects a release
   (mapping `1.2.0`/`v1.2.0` to the git ref `v1.2.0` and the image tag `1.2.0`, matching how `release.yml` tags
   images) or `main`/`next`, applied through a small generated wrapper overlay so no tracked file is edited.
3. **`install.sh`'s prerequisites drop to docker, kind, kubectl, git, curl, and OpenSSL** (git only for kubectl's
   kustomize to fetch a remote base). Go, Node.js, npm, and make are no longer needed to install BELTWISE; they stay
   required for `make kind-up`/contributing (CONTRIBUTING.md), which still builds from source.
4. **`install.sh` no longer starts a foreground console.** The sidecar at `:7890` is already up once `kind-up`/
   `kind-up-release` returns; the installer reports it instead of `exec`ing `kind-console` (kept, unchanged, as the
   dev-only hot-reload path for console feature work). `--no-console` is removed — there is nothing left to toggle.
5. **The quickstart's `read-only` `SandboxProfile` names `ghcr.io/ron96g/beltwise-runner:main`** (the published base
   runner image: node, git, ripgrep, the runner) instead of a stock image, so the example `repository-guide` agent
   (`read`, `grep`, `glob`, `publish_artifact` — no toolchain) can actually run.

## Consequences

- The documented install path (README, the guide, the agent guide) needs no `git clone`; `docs/guide/getting-started.md`
  leads with `curl … -o install.sh && ./install.sh`, and every console reference moved from `:3000` to `:7890`.
- Pinning to an unpublished commit still requires a checkout and `make kind-up`; `install.sh --version` only reaches
  tags/branches that were actually built and pushed by `images.yml`.
- The standalone (no-checkout) fetch path depends on `raw.githubusercontent.com` and GitHub-hosted kustomize bases
  being reachable and, for anything other than `main`, already pushed — it is exercised against the live repository
  only once this change lands on `main`; the kustomize-remote-fetch mechanism itself was verified against the current
  `main` (`examples/quickstart`) before writing this ADR.
- `controlplane/config/kind` keeps building `factory-manager`/`factory-ui` (unpublished, `:dev`) for contributors;
  `config/release` is the only overlay the public installer uses.
