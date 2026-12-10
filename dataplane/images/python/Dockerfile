# The Python toolchain image (ADR-0204): the runner base image (../../Dockerfile) extended with Python, make, pyyaml and
# jsonschema, and the tools the manifests SandboxProfile declares (yamlfmt). A tool the profile adds is added here, at
# the version the profile declares.
ARG BASE_IMAGE=factory-runner:dev
ARG GO_IMAGE=golang:1.26.11-bookworm

FROM ${GO_IMAGE} AS tools
ENV GOBIN=/out CGO_ENABLED=0
RUN go install github.com/google/yamlfmt/cmd/yamlfmt@v0.17.2

FROM ${BASE_IMAGE}
USER 0:0
RUN apt-get update \
 && apt-get install -y --no-install-recommends make python3 python3-yaml python3-jsonschema \
 && rm -rf /var/lib/apt/lists/* \
 && ln -sfn /usr/bin/python3 /usr/local/bin/python
COPY --from=tools /out/ /usr/local/bin/
USER 65532:65532
