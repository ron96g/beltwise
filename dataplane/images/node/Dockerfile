# The Node toolchain image (ADR-0204): the runner base image (../../Dockerfile, which already carries node and npm)
# extended with make/g++/python3 for native modules (node-gyp). Tools the node-build SandboxProfile declares go here.
ARG BASE_IMAGE=factory-runner:dev

FROM ${BASE_IMAGE}
USER 0:0
RUN apt-get update \
 && apt-get install -y --no-install-recommends make g++ python3 \
 && rm -rf /var/lib/apt/lists/*
USER 65532:65532
