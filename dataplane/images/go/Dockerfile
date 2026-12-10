# The Go toolchain image (ADR-0204): the runner base image (../../Dockerfile) extended with Go, make/gcc (cgo, -race)
# and the tools the go-build SandboxProfile declares (gotestsum, codespell). A tool the profile adds is added here, at
# the version the profile declares.
ARG BASE_IMAGE=factory-runner:dev
ARG GO_IMAGE=golang:1.26.11-bookworm

FROM ${GO_IMAGE} AS tools
ENV GOBIN=/out CGO_ENABLED=0
RUN go install gotest.tools/gotestsum@v1.13.0

FROM ${GO_IMAGE} AS go

FROM ${BASE_IMAGE}
USER 0:0
RUN apt-get update \
 && apt-get install -y --no-install-recommends make gcc libc6-dev python3 python3-venv \
 && rm -rf /var/lib/apt/lists/* \
 && python3 -m venv /opt/codespell \
 && /opt/codespell/bin/pip install --no-cache-dir --quiet codespell==2.4.3 \
 && ln -sfn /opt/codespell/bin/codespell /usr/local/bin/codespell
COPY --from=go /usr/local/go /usr/local/go
COPY --from=tools /out/ /usr/local/bin/
ENV PATH=/usr/local/go/bin:${PATH}
USER 65532:65532
