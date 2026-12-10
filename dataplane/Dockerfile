# The data-plane runner image for the kubernetes backend (ADR-0187 §2): node, git, ripgrep, the OpenCode SDK and the
# runner at /opt/factory/dataplane, run as the non-root uid 65532. Runner, check and discussion pods start it with
# `node /opt/factory/dataplane/runner.ts` (or src/runner/fetch-workspace.mjs in the init step); check pods run the
# profile's own image instead when it declares one (ADR-0199).
# ripgrep is required: the factory's code tools are OpenCode's **native** read/grep/glob (ADR-0119 §3), and its grep/glob
# shell out to `rg`. A run pod has no network (ADR-0187 §5), so OpenCode cannot fall back to downloading it — `rg` must
# be in the image.
# Override NODE_IMAGE to build from another registry; the default is pinned by digest, like the manager's.
ARG NODE_IMAGE=node:24-bookworm-slim@sha256:f3690d9da7fcdea20facb2f14f08cbd0f6e442164d8b4bae44f11e850597b48f
FROM ${NODE_IMAGE}
RUN apt-get update \
 && apt-get install -y --no-install-recommends git ca-certificates ripgrep \
 && rm -rf /var/lib/apt/lists/*
WORKDIR /opt/factory/dataplane
COPY package.json package-lock.json ./
RUN npm ci --omit=dev --no-audit --no-fund && npm cache clean --force
COPY tsconfig.json runner.ts ./
COPY src ./src
USER 65532:65532
ENV HOME=/tmp
ENTRYPOINT []
CMD ["node", "/opt/factory/dataplane/runner.ts"]
