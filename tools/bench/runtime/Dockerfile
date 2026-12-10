# Benchmark workload image (ADR-0198): Go + Node + git and this repository at a pinned commit, with module and npm
# caches pre-populated so builds measure the runtime, not the network.
FROM node:26-bookworm-slim AS node

FROM golang:1.26-bookworm
COPY --from=node /usr/local/bin/node /usr/local/bin/node
COPY --from=node /usr/local/lib/node_modules /usr/local/lib/node_modules
RUN ln -s /usr/local/lib/node_modules/npm/bin/npm-cli.js /usr/local/bin/npm \
 && apt-get update && apt-get install -y --no-install-recommends git time bc && rm -rf /var/lib/apt/lists/*
ENV GOFLAGS=-mod=mod GOTOOLCHAIN=local
COPY src.tar /tmp/src.tar
RUN mkdir /src && tar -xf /tmp/src.tar -C /src && rm /tmp/src.tar \
 && cd /src/controlplane && go mod download \
 && cd /src/ui && npm ci --ignore-scripts --no-audit --no-fund && rm -rf node_modules \
 && cd /src && git init -q && git -c user.email=b@b -c user.name=b add -A \
 && git -c user.email=b@b -c user.name=b commit -qm base
COPY agent-sim.mjs /bench/agent-sim.mjs
COPY workloads.sh /bench/workloads.sh
WORKDIR /src
