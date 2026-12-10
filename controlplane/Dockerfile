# Build the manager binary
# Override BASE_IMAGE to build from another registry, e.g. docker.io/library/golang:1.26
ARG BASE_IMAGE=golang:1.26
ARG NODE_IMAGE=node:24-bookworm-slim@sha256:f3690d9da7fcdea20facb2f14f08cbd0f6e442164d8b4bae44f11e850597b48f
FROM ${BASE_IMAGE} AS builder
ARG TARGETOS
ARG TARGETARCH

WORKDIR /workspace
# Copy the Go Modules manifests
COPY go.mod go.mod
COPY go.sum go.sum
# cache deps before building and copying source so that we don't need to re-download as much
# and so that source changes don't invalidate our downloaded layer
RUN go mod download

# Copy the Go source (relies on .dockerignore to filter)
COPY . .

# Build
# the GOARCH has no default value to allow the binary to be built according to the host where the command
# was called. For example, if we call make docker-build in a local env which has the Apple Silicon M1 SO
# the docker BUILDPLATFORM arg will be linux/arm64 when for Apple x86 it will be linux/amd64. Therefore,
# by leaving it empty we can ensure that the container and binary shipped on it will have the same platform.
RUN CGO_ENABLED=0 GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH} go build -a -o manager ./cmd \
 && CGO_ENABLED=0 GOOS=${TARGETOS:-linux} GOARCH=${TARGETARCH} go build -o egress ./cmd/egress

# The Mermaid parser publish_artifact validates diagrams with (ADR-0160), installed from its lockfile.
FROM ${NODE_IMAGE} AS mermaid
WORKDIR /mermaid-check
COPY mermaid-check/package.json mermaid-check/package-lock.json mermaid-check/check.mjs ./
RUN npm ci --omit=dev --no-audit --no-fund

# Node (the mermaid-check helper, ADR-0160) and git (the workspace bundle of a runner pod, the export ingest, the mirrors,
# ADR-0187 Resolved question 15), on the same pinned slim base as the runner image; non-root.
FROM ${NODE_IMAGE}
RUN apt-get update \
 && apt-get install -y --no-install-recommends git ca-certificates \
 && rm -rf /var/lib/apt/lists/*
WORKDIR /
COPY --from=builder /workspace/manager .
# The egress allowlist proxy (ADR-0202) ships in the same image, run as its own Deployment.
COPY --from=builder /workspace/egress .
COPY --from=mermaid /mermaid-check /mermaid-check
ENV FACTORY_NODE=/usr/local/bin/node FACTORY_MERMAID_CHECK=/mermaid-check/check.mjs HOME=/tmp
USER 65532:65532

ENTRYPOINT ["/manager"]
